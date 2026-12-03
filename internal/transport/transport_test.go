package transport

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

func TestDryRunTransport(t *testing.T) {
	tr := NewDryRunTransport(nil)
	snap := protocol.DisplaySnapshot{Mode: protocol.ModeWorking, ActiveAgents: 1, Workspace: "demo"}
	if err := tr.Send(context.Background(), []byte{1, 2, 3}, snap); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if tr.Sent != 1 || tr.LastSize != 3 || tr.LastSnap.Mode != protocol.ModeWorking {
		t.Fatalf("unexpected dry-run state: sent=%d size=%d snap=%+v", tr.Sent, tr.LastSize, tr.LastSnap)
	}
}

func TestRFCOMMTransportWithMockHelper(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "mock-transport.sh")
	script := `#!/bin/sh
echo '{"ready":true,"message":"mock open"}'
while IFS= read -r path; do
  if [ -f "$path" ]; then
    echo '{"ok":true,"message":"sent"}'
  else
    echo '{"ok":false,"message":"missing file"}'
  fi
done
`
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock helper: %v", err)
	}

	tr := NewRFCOMMTransport(RFCOMMOptions{
		BinaryPath:     helper,
		Address:        "AA:BB:CC:DD:EE:FF",
		Channel:        1,
		InitialBackoff: 50 * time.Millisecond,
		MaxBackoff:     200 * time.Millisecond,
		SendTimeout:    2 * time.Second,
	})
	defer tr.Close()

	snap := protocol.DisplaySnapshot{Mode: protocol.ModeDone, Workspace: "demo"}
	if err := tr.Send(context.Background(), []byte("packet-bytes"), snap); err != nil {
		t.Fatalf("first Send failed: %v", err)
	}
	if !tr.Connected() {
		t.Fatalf("expected Connected() == true")
	}
	if err := tr.Send(context.Background(), []byte("packet-bytes-2"), snap); err != nil {
		t.Fatalf("second Send failed: %v", err)
	}
}

func TestResolveBinaryIgnoresWorkingDirectoryBin(t *testing.T) {
	dir := t.TempDir()
	localBinDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(localBinDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	localBin := filepath.Join(localBinDir, "minitoo-transport")
	if err := os.WriteFile(localBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	t.Chdir(dir)
	t.Setenv("PATH", "")

	if got, err := ResolveBinary(""); err == nil {
		t.Fatalf("expected ResolveBinary to ignore ./bin/minitoo-transport, got %q", got)
	}

	got, err := ResolveBinary(localBin)
	if err != nil || got != localBin {
		t.Fatalf("expected explicit configured path to succeed, got %q err=%v", got, err)
	}
}
