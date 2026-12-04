package daemon

import (
	"bytes"
	"context"
	"image/png"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/calendar"
	"github.com/ronan-s1/cursor-minitoo/internal/config"
	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
	"github.com/ronan-s1/cursor-minitoo/internal/render"
	"github.com/ronan-s1/cursor-minitoo/internal/transport"
)

func TestDaemonEndToEndDryRun(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.SocketPath = filepath.Join(dir, "minitoo.sock")
	cfg.Debounce = config.Duration{Duration: 20 * time.Millisecond}
	cfg.DryRun = true

	tr := transport.NewDryRunTransport(nil)
	d := New(cfg, tr, log.New(io.Discard, "", 0))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.Run(ctx)
	}()

	select {
	case <-d.Ready():
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not become ready")
	}

	// 1. Send beforeSubmitPrompt hook -> WORKING.
	resp, err := SendRequest(cfg.SocketPath, protocol.Request{
		Type: protocol.RequestHook,
		Hook: &protocol.HookEvent{
			ConversationID: "conv-1",
			HookEventName:  "beforeSubmitPrompt",
			WorkspaceRoots: []string{"/Users/ronan/code/personal/cursor-minitoo"},
		},
	}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot == nil {
		t.Fatalf("hook request failed: err=%v resp=%+v", err, resp)
	}
	if resp.Snapshot.Mode != protocol.ModeWorking || resp.Snapshot.Workspace != "cursor-minitoo" {
		t.Fatalf("expected WORKING cursor-minitoo, got %+v", resp.Snapshot)
	}

	// 2. Query status.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeWorking {
		t.Fatalf("status failed: err=%v resp=%+v", err, resp)
	}

	// 3. Stop hook -> DONE.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{
		Type: protocol.RequestHook,
		Hook: &protocol.HookEvent{
			ConversationID: "conv-1",
			HookEventName:  "stop",
			Status:         "completed",
		},
	}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeDone {
		t.Fatalf("stop hook failed: err=%v resp=%+v", err, resp)
	}

	// 4. Ack -> IDLE.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestAck}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeIdle {
		t.Fatalf("ack failed: err=%v resp=%+v", err, resp)
	}

	// 5. Manual send -> ERROR.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{
		Type:      protocol.RequestSend,
		Mode:      protocol.ModeError,
		Workspace: "manual-test",
	}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeError {
		t.Fatalf("send failed: err=%v resp=%+v", err, resp)
	}

	// Wait briefly for debounced render to flush to DryRunTransport.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		sent, lastSnap, _ := tr.Stats()
		if sent > 0 && lastSnap.Mode == protocol.ModeError {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	sent, lastSnap, lastSize := tr.Stats()
	if sent == 0 || lastSnap.Mode != protocol.ModeError || lastSize == 0 {
		t.Fatalf("expected DryRunTransport to receive ERROR frame, got sent=%d snap=%+v size=%d", sent, lastSnap, lastSize)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("daemon Run returned error: %v", err)
	}
}

func TestDaemonSocketSafety(t *testing.T) {
	dir := t.TempDir()

	// 1. Refuse non-socket path and preserve its contents.
	regularFile := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(regularFile, []byte("keep me"), 0o600); err != nil {
		t.Fatalf("write regular file: %v", err)
	}
	cfg := config.Default()
	cfg.SocketPath = regularFile
	cfg.DryRun = true
	d := New(cfg, transport.NewDryRunTransport(nil), log.New(io.Discard, "", 0))
	if err := d.Run(context.Background()); err == nil {
		t.Fatalf("expected error for non-socket path")
	}
	data, err := os.ReadFile(regularFile)
	if err != nil || string(data) != "keep me" {
		t.Fatalf("regular file was modified or deleted: err=%v data=%q", err, string(data))
	}

	// 2. Refuse displacing an active listener.
	sockPath := filepath.Join(dir, "live.sock")
	cfg1 := config.Default()
	cfg1.SocketPath = sockPath
	cfg1.DryRun = true
	d1 := New(cfg1, transport.NewDryRunTransport(nil), log.New(io.Discard, "", 0))
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() { errCh1 <- d1.Run(ctx1) }()
	select {
	case <-d1.Ready():
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon 1 did not become ready")
	}

	d2 := New(cfg1, transport.NewDryRunTransport(nil), log.New(io.Discard, "", 0))
	if err := d2.Run(context.Background()); err == nil {
		t.Fatalf("expected second daemon to fail against live socket")
	}
	// First daemon must still be reachable.
	resp, err := SendRequest(sockPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
	if err != nil || !resp.OK {
		t.Fatalf("first daemon unreachable after rejected second start: err=%v resp=%+v", err, resp)
	}
	cancel1()
	if err := <-errCh1; err != nil {
		t.Fatalf("daemon 1 Run returned error: %v", err)
	}

	// 3. Stale socket file is cleaned up and replaced.
	stalePath := filepath.Join(dir, "stale.sock")
	ln, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatalf("listen stale: %v", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()

	cfg3 := config.Default()
	cfg3.SocketPath = stalePath
	cfg3.DryRun = true
	d3 := New(cfg3, transport.NewDryRunTransport(nil), log.New(io.Discard, "", 0))
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	errCh3 := make(chan error, 1)
	go func() { errCh3 <- d3.Run(ctx3) }()
	select {
	case <-d3.Ready():
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon 3 did not replace stale socket")
	}
	cancel3()
	if err := <-errCh3; err != nil {
		t.Fatalf("daemon 3 Run returned error: %v", err)
	}

	// 4. Non-ECONNREFUSED dial error (e.g., permission denied) must NOT unlink the socket.
	if os.Geteuid() != 0 {
		noPermPath := filepath.Join(dir, "noperm.sock")
		ln4, err := net.Listen("unix", noPermPath)
		if err != nil {
			t.Fatalf("listen noperm: %v", err)
		}
		defer ln4.Close()
		if err := os.Chmod(noPermPath, 0o000); err != nil {
			t.Fatalf("chmod noperm: %v", err)
		}
		defer os.Chmod(noPermPath, 0o600)
		if err := ensureSocketAvailable(noPermPath); err == nil {
			t.Fatalf("expected error for unreadable socket")
		}
		if _, err := os.Lstat(noPermPath); err != nil {
			t.Fatalf("unreadable socket was unlinked: %v", err)
		}
	}

	// 5. Shutdown does not unlink a replaced path (SetUnlinkOnClose(false) + SameFile).
	replacedPath := filepath.Join(dir, "replaced.sock")
	cfg5 := config.Default()
	cfg5.SocketPath = replacedPath
	cfg5.DryRun = true
	d5 := New(cfg5, transport.NewDryRunTransport(nil), log.New(io.Discard, "", 0))
	ctx5, cancel5 := context.WithCancel(context.Background())
	errCh5 := make(chan error, 1)
	go func() { errCh5 <- d5.Run(ctx5) }()
	select {
	case <-d5.Ready():
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon 5 did not become ready")
	}
	if err := os.Remove(replacedPath); err != nil {
		t.Fatalf("remove replacedPath: %v", err)
	}
	if err := os.WriteFile(replacedPath, []byte("new-owner"), 0o600); err != nil {
		t.Fatalf("write replacement: %v", err)
	}
	cancel5()
	if err := <-errCh5; err != nil {
		t.Fatalf("daemon 5 Run returned error: %v", err)
	}
	if got, err := os.ReadFile(replacedPath); err != nil || string(got) != "new-owner" {
		t.Fatalf("daemon shutdown removed replaced path: err=%v data=%q", err, string(got))
	}
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mt-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestDaemonExpiryDetectedAfterStatusRead(t *testing.T) {
	dir := shortTempDir(t)
	cfg := config.Default()
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.DoneTimeout = config.Duration{Duration: 80 * time.Millisecond}
	cfg.Debounce = config.Duration{Duration: 10 * time.Millisecond}
	cfg.DryRun = true

	tr := transport.NewDryRunTransport(nil)
	d := New(cfg, tr, log.New(io.Discard, "", 0))
	d.tickInterval = 150 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	select {
	case <-d.Ready():
	case err := <-errCh:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not become ready")
	}

	// Transition to DONE and wait for DONE to be sent to transport.
	if _, err := SendRequest(cfg.SocketPath, protocol.Request{
		Type: protocol.RequestHook,
		Hook: &protocol.HookEvent{ConversationID: "c1", HookEventName: "stop", Status: "completed"},
	}, 500*time.Millisecond); err != nil {
		t.Fatalf("stop hook: %v", err)
	}
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		sent, snap, _ := tr.Stats()
		if sent > 0 && snap.Mode == protocol.ModeDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, snap, _ := tr.Stats(); snap.Mode != protocol.ModeDone {
		t.Fatalf("expected DONE sent, got %s", snap.Mode)
	}

	// Wait past DoneTimeout, then call RequestStatus so Snapshot() prunes before Tick().
	time.Sleep(100 * time.Millisecond)
	resp, err := SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeIdle {
		t.Fatalf("expected status IDLE after expiry, got err=%v resp=%+v", err, resp)
	}

	// Next tick must still flush IDLE to the transport.
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		_, snap, _ := tr.Stats()
		if snap.Mode == protocol.ModeIdle {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_, snap, _ := tr.Stats()
	t.Fatalf("expected transport to update to IDLE after status pruned expired session, still %s", snap.Mode)
}

func TestDaemonBoundedDebounceDuringSustainedTraffic(t *testing.T) {
	dir := shortTempDir(t)
	cfg := config.Default()
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.Debounce = config.Duration{Duration: 60 * time.Millisecond}
	cfg.DryRun = true

	tr := transport.NewDryRunTransport(nil)
	d := New(cfg, tr, log.New(io.Discard, "", 0))
	d.tickInterval = 5 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	select {
	case <-d.Ready():
	case err := <-errCh:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not become ready")
	}

	// Send hook updates every 20ms (< 60ms debounce) until a frame flushes (or 2s timeout).
	// Without a bounded debounce deadline, continuous <60ms traffic would starve flush forever.
	deadline := time.Now().Add(2 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		tool := "ToolA"
		if i%2 == 0 {
			tool = "ToolB"
		}
		if _, err := SendRequest(cfg.SocketPath, protocol.Request{
			Type: protocol.RequestHook,
			Hook: &protocol.HookEvent{ConversationID: "busy", HookEventName: "preToolUse", ToolName: tool},
		}, 500*time.Millisecond); err != nil {
			t.Fatalf("hook %d: %v", i, err)
		}
		if sent, _, _ := tr.Stats(); sent > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected bounded debounce to flush during sustained traffic, got 0 sends")
}

type stubCalendarFetcher struct {
	events []calendar.Event
}

func (s *stubCalendarFetcher) FetchUpcoming(_ context.Context, _ time.Duration) ([]calendar.Event, error) {
	return s.events, nil
}

func TestDaemonCalendarMeetingAlertAndAck(t *testing.T) {
	dir := shortTempDir(t)
	cfg := config.Default()
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.Debounce = config.Duration{Duration: 10 * time.Millisecond}
	cfg.CalendarEnabled = true
	cfg.CalendarLead = config.Duration{Duration: 1 * time.Minute}
	cfg.CalendarPoll = config.Duration{Duration: 25 * time.Millisecond}
	cfg.DryRun = true

	tr := transport.NewDryRunTransport(nil)
	d := New(cfg, tr, log.New(io.Discard, "", 0))
	d.calFetcher = &stubCalendarFetcher{
		events: []calendar.Event{
			{
				ID:       "standup@1",
				Title:    "Team Standup",
				Calendar: "Work",
				Start:    time.Now().Add(45 * time.Second),
				End:      time.Now().Add(15 * time.Minute),
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	select {
	case <-d.Ready():
	case err := <-errCh:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not become ready")
	}

	// Wait for MEETING to be flushed to the transport.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sent, snap, _ := tr.Stats()
		if sent > 0 && snap.Mode == protocol.ModeMeeting && snap.Detail == "Team Standup" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, snap, _ := tr.Stats(); snap.Mode != protocol.ModeMeeting {
		t.Fatalf("expected MEETING alert flushed, got %+v", snap)
	}

	// Ack clears MEETING back to IDLE and does not re-trigger for the same event.
	resp, err := SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestAck}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE after ack, got err=%v resp=%+v", err, resp)
	}
	time.Sleep(80 * time.Millisecond)
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeIdle {
		t.Fatalf("expected meeting not to re-trigger after ack, got err=%v resp=%+v", err, resp)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("daemon Run returned error: %v", err)
	}
}

func TestDaemonQueuedMeetingsAdvanceOnAck(t *testing.T) {
	dir := shortTempDir(t)
	cfg := config.Default()
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.Debounce = config.Duration{Duration: 10 * time.Millisecond}
	cfg.CalendarEnabled = true
	cfg.CalendarLead = config.Duration{Duration: 5 * time.Minute}
	cfg.CalendarPoll = config.Duration{Duration: 25 * time.Millisecond}
	cfg.DryRun = true

	start1 := time.Now().Add(1 * time.Minute)
	start2 := time.Now().Add(2 * time.Minute)

	tr := transport.NewDryRunTransport(nil)
	d := New(cfg, tr, log.New(io.Discard, "", 0))
	d.calFetcher = &stubCalendarFetcher{
		events: []calendar.Event{
			{ID: "m1@1", Title: "First Call", Calendar: "Work", Start: start1, End: start1.Add(15 * time.Minute)},
			{ID: "m2@2", Title: "Second Call", Calendar: "Work", Start: start2, End: start2.Add(15 * time.Minute)},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	select {
	case <-d.Ready():
	case err := <-errCh:
		t.Fatalf("daemon exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not become ready")
	}

	// Wait for both meetings to be polled and queued, with First Call visible.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
		if err == nil && resp.Snapshot != nil && resp.Snapshot.Mode == protocol.ModeMeeting && resp.Snapshot.ActiveAgents == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	resp, err := SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestStatus}, 500*time.Millisecond)
	if err != nil || resp.Snapshot.Mode != protocol.ModeMeeting || resp.Snapshot.Detail != "First Call" || resp.Snapshot.ActiveAgents != 2 {
		t.Fatalf("expected First Call queued ahead of Second Call, got err=%v resp=%+v", err, resp)
	}
	if len(resp.Snapshot.HUDMascotPNG) != 0 {
		t.Fatal("ordinary status requests should not carry a mascot image")
	}
	hudStatus := protocol.Request{Type: protocol.RequestStatus, HUDMascot: true}
	resp, err = SendRequest(cfg.SocketPath, hudStatus, 500*time.Millisecond)
	if err != nil || resp.Snapshot == nil || !bytes.Equal(resp.Snapshot.HUDMascotPNG, render.HUDMascotPNG("cursor")) {
		t.Fatalf("expected Cursor fallback before any model was reported, got err=%v", err)
	}
	for _, ev := range []protocol.HookEvent{
		{ConversationID: "gemini", HookEventName: "beforeSubmitPrompt", Model: "gemini-4-neon"},
		{ConversationID: "gemini", HookEventName: "sessionEnd"},
	} {
		hookResp, hookErr := SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestHook, Hook: &ev}, 500*time.Millisecond)
		if hookErr != nil || !hookResp.OK {
			t.Fatalf("hook failed: err=%v resp=%+v", hookErr, hookResp)
		}
	}
	resp, err = SendRequest(cfg.SocketPath, hudStatus, 500*time.Millisecond)
	if err != nil || resp.Snapshot == nil || !bytes.Equal(resp.Snapshot.HUDMascotPNG, render.HUDMascotPNG("gemini")) ||
		bytes.Equal(resp.Snapshot.HUDMascotPNG, render.HUDMascotPNG("cursor")) {
		t.Fatalf("expected the visible meeting to switch to Gemini, got err=%v", err)
	}
	if _, err := png.Decode(bytes.NewReader(resp.Snapshot.HUDMascotPNG)); err != nil {
		t.Fatalf("invalid HUD mascot PNG: %v", err)
	}

	// First Ack advances to Second Call.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestAck, HUDMascot: true}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeMeeting || resp.Snapshot.Detail != "Second Call" || resp.Snapshot.ActiveAgents != 1 {
		t.Fatalf("expected Second Call after first ack, got err=%v resp=%+v", err, resp)
	}
	if !bytes.Equal(resp.Snapshot.HUDMascotPNG, render.HUDMascotPNG("gemini")) {
		t.Fatal("expected queued meeting to retain the last model mascot")
	}

	// Second Ack clears to IDLE.
	resp, err = SendRequest(cfg.SocketPath, protocol.Request{Type: protocol.RequestAck}, 500*time.Millisecond)
	if err != nil || !resp.OK || resp.Snapshot.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE after second ack, got err=%v resp=%+v", err, resp)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("daemon Run returned error: %v", err)
	}
}
