package render

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

func TestRenderAllModesAndPacketValidation(t *testing.T) {
	modes := []protocol.DisplaySnapshot{
		{Mode: protocol.ModeIdle},
		{Mode: protocol.ModeWorking, ActiveAgents: 2, Workspace: "cursor-minitoo", Detail: "Shell"},
		{Mode: protocol.ModeMeeting, Workspace: "Work", Detail: "DAILY STANDUP", MeetingStart: time.Date(2026, 12, 3, 15, 0, 0, 0, time.Local)},
		{Mode: protocol.ModeDone, Workspace: "cursor-minitoo"},
		{Mode: protocol.ModeError, Workspace: "cursor-minitoo", Detail: "Shell"},
	}

	for _, snap := range modes {
		frames, err := RenderFrames(snap, 8)
		if err != nil {
			t.Fatalf("RenderFrames(%s): %v", snap.Mode, err)
		}
		if len(frames) != 8 {
			t.Fatalf("expected 8 frames, got %d", len(frames))
		}
		for i, f := range frames {
			if len(f) != FrameSize {
				t.Fatalf("frame %d size=%d want=%d", i, len(f), FrameSize)
			}
		}

		packetFile, err := RenderPacketFile(snap, Options{FrameCount: 8, SpeedMs: 125})
		if err != nil {
			t.Fatalf("RenderPacketFile(%s): %v", snap.Mode, err)
		}
		verifyPacketFile(t, packetFile)
	}
}

func TestRenderDistinctModelLogos(t *testing.T) {
	models := []string{"claude-4.5-sonnet", "gemini-4-neon", "grok-4.7", "gpt-5.6", "muse-wonder-1.0", "kimi-k3", "glm-4.5", "composer-2.5"}
	mascots := make(map[string][]byte, len(models))
	blank := make([]byte, FrameSize)
	pal := palettes[protocol.ModeWorking]

	for _, m := range models {
		snap := protocol.DisplaySnapshot{
			Mode:         protocol.ModeWorking,
			Model:        m,
			ActiveAgents: 1,
			Workspace:    "cursor-minitoo",
		}
		buf := make([]byte, FrameSize)
		drawModelMascot(buf, snap, protocol.ModeWorking, pal, 0, 4)
		if bytes.Equal(buf, blank) {
			t.Fatalf("expected non-empty mascot for %s", m)
		}
		mascots[m] = buf

		pkt, err := RenderPacketFile(snap, Options{FrameCount: 4, SpeedMs: 125})
		if err != nil {
			t.Fatalf("RenderPacketFile(%s): %v", m, err)
		}
		verifyPacketFile(t, pkt)
	}

	// Verify every model renders a distinct mascot (independent of header text).
	for i := 0; i < len(models); i++ {
		for j := i + 1; j < len(models); j++ {
			a, b := models[i], models[j]
			if bytes.Equal(mascots[a], mascots[b]) {
				t.Fatalf("expected distinct mascot pixels for %s and %s", a, b)
			}
		}
	}
}

func TestIdleClaudeMascotNotCropped(t *testing.T) {
	frame := make([]byte, FrameSize)
	pal := palettes[protocol.ModeIdle]
	drawSleepingMascot(frame, protocol.DisplaySnapshot{Mode: protocol.ModeIdle, Model: "claude-4.5-sonnet"}, pal, 0, 8)

	// Clawd's arms extend to the full left edge of its downsampled 28x19 box (x=28..55, y=35..53),
	// whereas the torso only starts 2/12 of the way in (~x=33). Verify body pixels exist at the
	// left arm edge (x=28..31) so we know the arms aren't cropped.
	armPixels := 0
	for y := 35; y <= 53; y++ {
		for x := 28; x <= 31; x++ {
			off := (y*Width + x) * Channels
			if frame[off] == clawdBody[0] && frame[off+1] == clawdBody[1] && frame[off+2] == clawdBody[2] {
				armPixels++
			}
		}
	}
	if armPixels == 0 {
		t.Fatalf("expected Clawd's left arm pixels in x=28..31, found none (sprite cropped)")
	}
}

func TestZstdRoundTripPureGoAndCLI(t *testing.T) {
	snap := protocol.DisplaySnapshot{
		Mode:         protocol.ModeWorking,
		ActiveAgents: 3,
		Workspace:    "my-repo_1/test:2.0",
	}
	frames, err := RenderFrames(snap, 8)
	if err != nil {
		t.Fatalf("RenderFrames: %v", err)
	}
	raw := bytes.Join(frames, nil)

	// Pure-Go zstd compress + decompress.
	goCompressed, err := CompressFrames(frames, CompressOptions{UseCLI: false})
	if err != nil {
		t.Fatalf("CompressFrames pure Go: %v", err)
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatalf("zstd.NewReader: %v", err)
	}
	defer dec.Close()

	decompressed, err := dec.DecodeAll(goCompressed, nil)
	if err != nil {
		t.Fatalf("DecodeAll pure Go payload: %v", err)
	}
	if !bytes.Equal(raw, decompressed) {
		t.Fatalf("pure Go round-trip mismatch: got %d bytes, want %d", len(decompressed), len(raw))
	}

	// If zstd CLI is installed, verify both cross-compatibility (zstd -d decodes pure Go)
	// and CLI compression round-trip.
	if zstdPath, err := exec.LookPath("zstd"); err == nil {
		cmd := exec.Command(zstdPath, "-d", "-q", "--stdout")
		cmd.Stdin = bytes.NewReader(goCompressed)
		cliOut, err := cmd.Output()
		if err != nil {
			t.Fatalf("zstd -d failed on pure-Go payload: %v", err)
		}
		if !bytes.Equal(raw, cliOut) {
			t.Fatalf("zstd -d output mismatch on pure-Go payload")
		}

		cliCompressed, err := CompressFrames(frames, CompressOptions{UseCLI: true, CLIPath: zstdPath})
		if err != nil {
			t.Fatalf("CompressFrames CLI: %v", err)
		}
		cliDec, err := dec.DecodeAll(cliCompressed, nil)
		if err != nil {
			t.Fatalf("DecodeAll CLI payload: %v", err)
		}
		if !bytes.Equal(raw, cliDec) {
			t.Fatalf("CLI round-trip mismatch")
		}
	}
}

// verifyPacketFile mirrors the exact validation checks in MiniTooTransport.swift.
func verifyPacketFile(t *testing.T, data []byte) {
	t.Helper()
	offset := 0
	count := 0
	for offset+2 <= len(data) {
		pktLen := int(binary.LittleEndian.Uint16(data[offset : offset+2]))
		offset += 2
		if pktLen < 7 || pktLen > 1024 || offset+pktLen > len(data) {
			t.Fatalf("invalid packet length %d at offset %d", pktLen, offset)
		}
		pkt := data[offset : offset+pktLen]
		offset += pktLen
		if pkt[0] != 0x01 || pkt[len(pkt)-1] != 0x02 {
			t.Fatalf("invalid packet envelope delimiters: start=0x%02x end=0x%02x", pkt[0], pkt[len(pkt)-1])
		}
		declared := int(binary.LittleEndian.Uint16(pkt[1:3]))
		if declared != len(pkt)-4 {
			t.Fatalf("declared len %d != actual %d", declared, len(pkt)-4)
		}
		if pkt[3] != CommandAnim {
			t.Fatalf("unexpected command 0x%02x", pkt[3])
		}
		var checksum uint16
		for _, b := range pkt[1 : len(pkt)-3] {
			checksum += uint16(b)
		}
		expected := binary.LittleEndian.Uint16(pkt[len(pkt)-3 : len(pkt)-1])
		if checksum != expected {
			t.Fatalf("checksum mismatch: got 0x%04x want 0x%04x", checksum, expected)
		}
		count++
	}
	if offset != len(data) || count == 0 {
		t.Fatalf("trailing bytes or empty packet file: offset=%d len=%d count=%d", offset, len(data), count)
	}
}

func TestMeetingBadgeShowsStartTimeOrNeutralFallback(t *testing.T) {
	start := time.Date(2026, 12, 3, 15, 5, 0, 0, time.Local)
	got := badgeFor(protocol.DisplaySnapshot{Mode: protocol.ModeMeeting, MeetingStart: start})
	if got != "3:05PM" {
		t.Fatalf("expected 3:05PM badge for meeting start, got %q", got)
	}

	gotFallback := badgeFor(protocol.DisplaySnapshot{Mode: protocol.ModeMeeting})
	if gotFallback != "SOON" {
		t.Fatalf("expected timing-neutral SOON fallback without start time, got %q", gotFallback)
	}
}
