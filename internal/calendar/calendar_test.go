package calendar

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatcherTriggersOnceWithinLeadTime(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 58, 0, 0, time.UTC)
	w := NewWatcher(1*time.Minute, func() time.Time { return now })

	ev := Event{
		ID:       "standup@1234",
		Title:    "Daily Standup",
		Calendar: "Work",
		Start:    time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC),
		End:      time.Date(2026, 12, 3, 15, 15, 0, 0, time.UTC),
	}

	// 2 minutes before: too early.
	if got := w.Check([]Event{ev}); len(got) != 0 {
		t.Fatalf("expected no alert 2m early, got %+v", got)
	}

	// Exactly 1 minute before: triggers once.
	now = now.Add(1 * time.Minute)
	got := w.Check([]Event{ev})
	if len(got) != 1 || got[0].ID != ev.ID {
		t.Fatalf("expected 1 due event at T-1m, got %+v", got)
	}

	// Polling again 15s later: already seen, must not re-trigger.
	now = now.Add(15 * time.Second)
	if got := w.Check([]Event{ev}); len(got) != 0 {
		t.Fatalf("expected deduped event, got %+v", got)
	}

	// An event that started 5 minutes ago must not trigger on startup.
	oldEv := Event{
		ID:    "old@999",
		Title: "Old Meeting",
		Start: now.Add(-5 * time.Minute),
		End:   now.Add(25 * time.Minute),
	}
	if got := w.Check([]Event{oldEv}); len(got) != 0 {
		t.Fatalf("expected old started event to be ignored, got %+v", got)
	}
}

func TestResolveBinaryIgnoresWorkingDirectoryBin(t *testing.T) {
	dir := t.TempDir()
	localBinDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(localBinDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	localBin := filepath.Join(localBinDir, "minitoo-calendar")
	if err := os.WriteFile(localBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	t.Chdir(dir)
	t.Setenv("PATH", "")

	if got, err := ResolveBinary(""); err == nil {
		t.Fatalf("expected ResolveBinary to ignore ./bin/minitoo-calendar, got %q", got)
	}

	got, err := ResolveBinary(localBin)
	if err != nil || got != localBin {
		t.Fatalf("expected explicit configured path to succeed, got %q err=%v", got, err)
	}
}
