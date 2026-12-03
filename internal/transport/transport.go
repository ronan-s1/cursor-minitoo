package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

// Transport delivers encoded 0x8b packet files to the MiniToo (or a dry-run sink).
type Transport interface {
	Send(ctx context.Context, packetData []byte, snap protocol.DisplaySnapshot) error
	Connected() bool
	Close() error
}

// DryRunTransport logs rendered frames without touching Bluetooth hardware.
type DryRunTransport struct {
	mu       sync.Mutex
	logger   *log.Logger
	Sent     int
	LastSnap protocol.DisplaySnapshot
	LastSize int
}

// NewDryRunTransport creates a DryRunTransport.
func NewDryRunTransport(logger *log.Logger) *DryRunTransport {
	return &DryRunTransport{logger: logger}
}

func (d *DryRunTransport) Send(_ context.Context, packetData []byte, snap protocol.DisplaySnapshot) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Sent++
	d.LastSnap = snap
	d.LastSize = len(packetData)
	if d.logger != nil {
		d.logger.Printf("[dry-run] mode=%s agents=%d workspace=%q bytes=%d", snap.Mode, snap.ActiveAgents, snap.Workspace, len(packetData))
	}
	return nil
}

func (d *DryRunTransport) Connected() bool { return true }
func (d *DryRunTransport) Close() error    { return nil }

// Stats returns a thread-safe snapshot of dry-run send counters.
func (d *DryRunTransport) Stats() (int, protocol.DisplaySnapshot, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Sent, d.LastSnap, d.LastSize
}

type helperResponse struct {
	Ready      *bool  `json:"ready,omitempty"`
	OK         *bool  `json:"ok,omitempty"`
	Message    string `json:"message,omitempty"`
	Packets    int    `json:"packets,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
	ElapsedMs  int    `json:"elapsedMs,omitempty"`
	SawRequest *bool  `json:"sawRequest,omitempty"`
	SawAck     *bool  `json:"sawAck,omitempty"`
}

// RFCOMMOptions configures RFCOMMTransport.
type RFCOMMOptions struct {
	BinaryPath     string
	Address        string
	Channel        int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	SendTimeout    time.Duration
	Logger         *log.Logger
}

// RFCOMMTransport manages the long-lived Swift minitoo-transport child process.
type RFCOMMTransport struct {
	mu          sync.Mutex
	opts        RFCOMMOptions
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	connected   atomic.Bool
	backoff     time.Duration
	nextAttempt time.Time
	closed      bool
}

// NewRFCOMMTransport creates a new RFCOMMTransport.
func NewRFCOMMTransport(opts RFCOMMOptions) *RFCOMMTransport {
	if opts.Channel == 0 {
		opts.Channel = 1
	}
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = 1 * time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.SendTimeout <= 0 {
		opts.SendTimeout = 8 * time.Second
	}
	return &RFCOMMTransport{
		opts:    opts,
		backoff: opts.InitialBackoff,
	}
}

// ResolveBinary finds the minitoo-transport binary beside the running executable, in ./bin, or on PATH.
func ResolveBinary(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured, nil
		}
		return "", fmt.Errorf("configured transport binary not found: %s", configured)
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "minitoo-transport")
		if _, err := os.Stat(sibling); err == nil {
			return sibling, nil
		}
	}
	local := filepath.Join("bin", "minitoo-transport")
	if _, err := os.Stat(local); err == nil {
		if abs, err := filepath.Abs(local); err == nil {
			return abs, nil
		}
		return local, nil
	}
	if p, err := exec.LookPath("minitoo-transport"); err == nil {
		return p, nil
	}
	return "", errors.New("minitoo-transport binary not found (run `make build` or set transport_path)")
}

func (r *RFCOMMTransport) Connected() bool {
	return r.connected.Load()
}

func (r *RFCOMMTransport) Send(ctx context.Context, packetData []byte, _ protocol.DisplaySnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return errors.New("transport is closed")
	}
	if err := r.ensureConnectedLocked(ctx); err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp("", "minitoo-pkt-*.bin")
	if err != nil {
		return fmt.Errorf("create temp packet file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if err := tmpFile.Chmod(0o600); err != nil {
		tmpFile.Close()
		return fmt.Errorf("chmod temp packet file: %w", err)
	}
	if _, err := tmpFile.Write(packetData); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write temp packet file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp packet file: %w", err)
	}

	if _, err := io.WriteString(r.stdin, tmpPath+"\n"); err != nil {
		r.resetLocked()
		return fmt.Errorf("write to transport stdin: %w", err)
	}

	resp, err := r.readResponseLocked(ctx, r.opts.SendTimeout)
	if err != nil {
		r.resetLocked()
		return err
	}
	if resp.OK == nil || !*resp.OK {
		msg := resp.Message
		if msg == "" {
			msg = "transport rejected packet"
		}
		r.resetLocked()
		return fmt.Errorf("transport send failed: %s", msg)
	}
	return nil
}

func (r *RFCOMMTransport) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.resetLocked()
	return nil
}

func (r *RFCOMMTransport) ensureConnectedLocked(ctx context.Context) error {
	if r.connected.Load() && r.cmd != nil {
		return nil
	}
	now := time.Now()
	if !r.nextAttempt.IsZero() && now.Before(r.nextAttempt) {
		return fmt.Errorf("bluetooth reconnect backoff active (%s remaining)", r.nextAttempt.Sub(now).Round(time.Millisecond))
	}

	if r.opts.Address == "" {
		return errors.New("bluetooth address is not configured (set MINITOO_ADDRESS or config.json address)")
	}
	binPath, err := ResolveBinary(r.opts.BinaryPath)
	if err != nil {
		return err
	}

	cmd := exec.Command(binPath, r.opts.Address, strconv.Itoa(r.opts.Channel))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		r.recordFailureLocked()
		return fmt.Errorf("transport stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		r.recordFailureLocked()
		return fmt.Errorf("transport stdout pipe: %w", err)
	}
	if r.opts.Logger != nil {
		cmd.Stderr = r.opts.Logger.Writer()
	}

	if err := cmd.Start(); err != nil {
		r.recordFailureLocked()
		return fmt.Errorf("start transport %s: %w", binPath, err)
	}

	r.cmd = cmd
	r.stdin = stdin
	r.stdout = bufio.NewReader(stdout)

	resp, err := r.readResponseLocked(ctx, r.opts.SendTimeout)
	if err != nil {
		r.resetLocked()
		r.recordFailureLocked()
		return fmt.Errorf("transport startup failed: %w", err)
	}
	if resp.Ready == nil || !*resp.Ready {
		msg := resp.Message
		if msg == "" {
			msg = "transport not ready"
		}
		r.resetLocked()
		r.recordFailureLocked()
		return fmt.Errorf("transport not ready: %s", msg)
	}

	r.connected.Store(true)
	r.backoff = r.opts.InitialBackoff
	r.nextAttempt = time.Time{}
	if r.opts.Logger != nil {
		r.opts.Logger.Printf("connected to MiniToo %s on RFCOMM channel %d", r.opts.Address, r.opts.Channel)
	}
	return nil
}

func (r *RFCOMMTransport) recordFailureLocked() {
	r.nextAttempt = time.Now().Add(r.backoff)
	r.backoff *= 2
	if r.backoff > r.opts.MaxBackoff {
		r.backoff = r.opts.MaxBackoff
	}
}

func (r *RFCOMMTransport) resetLocked() {
	r.connected.Store(false)
	if r.stdin != nil {
		_ = r.stdin.Close()
		r.stdin = nil
	}
	if r.cmd != nil {
		if r.cmd.Process != nil {
			_ = r.cmd.Process.Kill()
		}
		_ = r.cmd.Wait()
		r.cmd = nil
	}
	r.stdout = nil
}

func (r *RFCOMMTransport) readResponseLocked(ctx context.Context, timeout time.Duration) (helperResponse, error) {
	type readResult struct {
		line string
		err  error
	}
	ch := make(chan readResult, 1)
	reader := r.stdout
	go func() {
		line, err := reader.ReadString('\n')
		ch <- readResult{line: line, err: err}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return helperResponse{}, ctx.Err()
	case <-timer.C:
		return helperResponse{}, fmt.Errorf("timeout waiting for transport response after %s", timeout)
	case res := <-ch:
		if res.err != nil {
			return helperResponse{}, fmt.Errorf("read transport response: %w", res.err)
		}
		var resp helperResponse
		if err := json.Unmarshal([]byte(res.line), &resp); err != nil {
			return helperResponse{}, fmt.Errorf("parse transport response %q: %w", res.line, err)
		}
		return resp, nil
	}
}
