package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/calendar"
	"github.com/ronan-s1/cursor-minitoo/internal/config"
	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
	"github.com/ronan-s1/cursor-minitoo/internal/render"
	"github.com/ronan-s1/cursor-minitoo/internal/state"
	"github.com/ronan-s1/cursor-minitoo/internal/transport"
)

// Daemon listens on a Unix socket for Cursor hook events and renders updates to the MiniToo.
type Daemon struct {
	cfg          config.Config
	tracker      *state.Tracker
	tr           transport.Transport
	calFetcher   calendar.Fetcher
	logger       *log.Logger
	tickInterval time.Duration

	dirtyCh     chan struct{}
	immediateCh chan struct{}
	readyCh     chan struct{}
	readyMu     sync.Once
	cancel      context.CancelFunc

	cardsMu   sync.Mutex
	cards     []*pendingCard
	cardSeq   uint64
	cardDelay time.Duration
}

// New constructs a Daemon from config and transport.
func New(cfg config.Config, tr transport.Transport, logger *log.Logger) *Daemon {
	if logger == nil {
		logger = log.New(os.Stderr, "minitoo: ", log.LstdFlags)
	}
	var calFetcher calendar.Fetcher
	if cfg.CalendarEnabled && !cfg.DryRun {
		calFetcher = &calendar.HelperFetcher{BinaryPath: cfg.CalendarPath}
	}
	return &Daemon{
		cfg: cfg,
		tracker: state.NewTracker(state.Options{
			DoneTimeout: cfg.DoneTimeout.Duration,
			StaleTTL:    cfg.StaleTTL.Duration,
		}),
		tr:           tr,
		calFetcher:   calFetcher,
		logger:       logger,
		tickInterval: 1 * time.Second,
		dirtyCh:      make(chan struct{}, 1),
		immediateCh:  make(chan struct{}, 1),
		readyCh:      make(chan struct{}),
		cardDelay:    cardShowDelay,
	}
}

// Ready returns a channel closed once the Unix socket is listening.
func (d *Daemon) Ready() <-chan struct{} {
	return d.readyCh
}

// Run starts the Unix socket server and render loop until ctx is canceled.
func (d *Daemon) Run(ctx context.Context) error {
	if err := d.cfg.Validate(); err != nil {
		return err
	}

	sockDir := filepath.Dir(d.cfg.SocketPath)
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		return fmt.Errorf("create socket dir %s: %w", sockDir, err)
	}
	lockFile, err := acquireSocketLock(d.cfg.SocketPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}()

	if err := ensureSocketAvailable(d.cfg.SocketPath); err != nil {
		return err
	}

	ln, err := net.Listen("unix", d.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", d.cfg.SocketPath, err)
	}
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(d.cfg.SocketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(d.cfg.SocketPath)
		return fmt.Errorf("chmod socket %s: %w", d.cfg.SocketPath, err)
	}
	sockInfo, _ := os.Lstat(d.cfg.SocketPath)
	defer func() {
		_ = ln.Close()
		if curInfo, err := os.Lstat(d.cfg.SocketPath); err == nil && sockInfo != nil && os.SameFile(sockInfo, curInfo) {
			_ = os.Remove(d.cfg.SocketPath)
		}
		_ = d.tr.Close()
	}()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.cancel = cancel

	d.logger.Printf("daemon listening on %s (dry_run=%v)", d.cfg.SocketPath, d.cfg.DryRun)
	d.readyMu.Do(func() { close(d.readyCh) })

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.renderLoop(runCtx)
	}()

	if d.cfg.CalendarEnabled && d.calFetcher != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.calendarLoop(runCtx)
		}()
	}

	go func() {
		<-runCtx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if runCtx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			d.logger.Printf("accept error: %v", err)
			continue
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			d.handleConn(c)
		}(conn)
	}

	wg.Wait()
	return nil
}

func acquireSocketLock(socketPath string) (*os.File, error) {
	lockPath := socketPath + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open socket lock %s: %w", lockPath, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("daemon already running on %s", socketPath)
		}
		return nil, fmt.Errorf("lock socket %s: %w", lockPath, err)
	}
	return f, nil
}

func ensureSocketAvailable(socketPath string) error {
	fi, err := os.Lstat(socketPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat socket %s: %w", socketPath, err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to remove non-socket path %s", socketPath)
	}
	conn, err := net.DialTimeout("unix", socketPath, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("daemon already running on %s", socketPath)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("cannot verify socket %s is stale: %w", socketPath, err)
	}
	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket %s: %w", socketPath, err)
	}
	return nil
}

func (d *Daemon) calendarLoop(ctx context.Context) {
	watcher := calendar.NewWatcher(d.cfg.CalendarLead.Duration, nil)
	pollInterval := d.cfg.CalendarPoll.Duration
	if pollInterval <= 0 {
		pollInterval = 15 * time.Second
	}
	window := d.cfg.CalendarLead.Duration + 30*time.Second

	var lastErr string
	poll := func() {
		events, err := d.calFetcher.FetchUpcoming(ctx, window)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			msg := err.Error()
			if msg != lastErr {
				d.logger.Printf("calendar poll error: %v", err)
				lastErr = msg
			}
			return
		}
		lastErr = ""
		for _, ev := range watcher.Check(events) {
			d.logger.Printf("meeting alert")
			d.tracker.SetMeeting(ev.ID, ev.Title, ev.Calendar, ev.Start)
			d.notifyImmediate()
		}
	}

	poll()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func (d *Daemon) notifyDirty() {
	select {
	case d.dirtyCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) notifyImmediate() {
	select {
	case d.immediateCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) renderLoop(ctx context.Context) {
	ticker := time.NewTicker(d.tickInterval)
	defer ticker.Stop()

	var (
		debounceTimer *time.Timer
		debounceCh    <-chan time.Time
		debounceSince time.Time
		lastSentKey   string
		lastSendOK    bool
	)

	stopDebounce := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceCh = nil
		}
		debounceSince = time.Time{}
	}

	flush := func() {
		debounceSince = time.Time{}
		snap := d.tracker.Snapshot()
		snap.Connected = d.tr.Connected()
		snap.DryRun = d.cfg.DryRun

		key := snap.VisualKey()
		if lastSendOK && key == lastSentKey {
			return
		}
		// Stay completely silent when idle and not already connected to the MiniToo.
		if snap.Mode == protocol.ModeIdle && !d.tr.Connected() {
			lastSentKey = key
			lastSendOK = true
			return
		}

		packetFile, err := render.RenderPacketFile(snap, render.Options{
			FrameCount:  d.cfg.FrameCount,
			SpeedMs:     d.cfg.SpeedMs,
			UseZstdCLI:  d.cfg.UseZstdCLI,
			ZstdCLIPath: d.cfg.ZstdCLIPath,
		})
		if err != nil {
			d.logger.Printf("render error: %v", err)
			lastSendOK = false
			return
		}

		if err := d.tr.Send(ctx, packetFile, snap); err != nil {
			d.logger.Printf("transport send error: %v", err)
			lastSendOK = false
			return
		}
		lastSentKey = key
		lastSendOK = true
	}

	for {
		select {
		case <-ctx.Done():
			stopDebounce()
			return

		case <-d.immediateCh:
			stopDebounce()
			flush()

		case <-d.dirtyCh:
			if d.cfg.Debounce.Duration <= 0 {
				flush()
				continue
			}
			maxDebounce := 4 * d.cfg.Debounce.Duration
			if debounceTimer == nil {
				debounceSince = time.Now()
				debounceTimer = time.NewTimer(d.cfg.Debounce.Duration)
				debounceCh = debounceTimer.C
			} else {
				elapsed := time.Since(debounceSince)
				if elapsed >= maxDebounce {
					stopDebounce()
					flush()
					continue
				}
				wait := d.cfg.Debounce.Duration
				if rem := maxDebounce - elapsed; rem < wait {
					wait = rem
				}
				since := debounceSince
				stopDebounce()
				debounceSince = since
				debounceTimer = time.NewTimer(wait)
				debounceCh = debounceTimer.C
			}

		case <-debounceCh:
			debounceTimer = nil
			debounceCh = nil
			flush()

		case <-ticker.C:
			d.expireCards()
			snap, changed := d.tracker.Tick()
			if changed || snap.VisualKey() != lastSentKey || (!lastSendOK && snap.Mode != protocol.ModeIdle) {
				flush()
			}
		}
	}
}

func (d *Daemon) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !scanner.Scan() {
		return
	}

	var req protocol.Request
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		d.writeResponse(conn, protocol.Response{OK: false, Error: "invalid JSON request"})
		return
	}

	var snap protocol.DisplaySnapshot
	switch req.Type {
	case protocol.RequestHook:
		if req.Hook == nil {
			d.writeResponse(conn, protocol.Response{OK: false, Error: "missing hook payload"})
			return
		}
		snap = d.tracker.ApplyHook(*req.Hook)
		if d.clearCardsForEvent(*req.Hook) {
			snap = d.tracker.Snapshot()
		}
		d.notifyDirty()

	case protocol.RequestCardPending:
		if req.Hook == nil {
			d.writeResponse(conn, protocol.Response{OK: false, Error: "missing hook payload"})
			return
		}
		d.cardPending(*req.Hook)
		snap = d.tracker.Snapshot()

	case protocol.RequestAck:
		if s, clearedMeeting := d.tracker.AckMeeting(); clearedMeeting {
			snap = s
		} else {
			d.removeCards(func(*pendingCard) bool { return true })
			snap = d.tracker.Ack()
		}
		d.notifyDirty()

	case protocol.RequestStatus:
		snap = d.tracker.Snapshot()

	case protocol.RequestSend:
		mode, ok := protocol.ParseMode(string(req.Mode))
		if !ok {
			d.writeResponse(conn, protocol.Response{OK: false, Error: fmt.Sprintf("invalid mode %q", req.Mode)})
			return
		}
		snap = d.tracker.SetManual(mode, req.Model, req.Workspace, req.Detail, req.ActiveCount)
		d.notifyDirty()

	case protocol.RequestApproveDecision:
		if err := d.decide(req.Decision); err != nil {
			d.writeResponse(conn, protocol.Response{OK: false, Error: err.Error()})
			return
		}
		d.writeResponse(conn, protocol.Response{OK: true, Decision: req.Decision})
		return

	case protocol.RequestShutdown:
		d.writeResponse(conn, protocol.Response{OK: true})
		if d.cancel != nil {
			d.cancel()
		}
		return

	default:
		d.writeResponse(conn, protocol.Response{OK: false, Error: fmt.Sprintf("unknown request type %q", req.Type)})
		return
	}

	snap.Connected = d.tr.Connected()
	snap.DryRun = d.cfg.DryRun
	d.writeResponse(conn, protocol.Response{OK: true, Snapshot: &snap})
}

func (d *Daemon) writeResponse(conn net.Conn, resp protocol.Response) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = conn.Write(data)
}
