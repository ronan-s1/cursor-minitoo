package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Event represents an upcoming calendar event returned by the macOS EventKit helper.
type Event struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Calendar string    `json:"calendar"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
}

// Fetcher returns upcoming non-all-day calendar events within the lookahead window.
type Fetcher interface {
	FetchUpcoming(ctx context.Context, window time.Duration) ([]Event, error)
}

// HelperFetcher invokes the compiled Swift minitoo-calendar binary.
type HelperFetcher struct {
	BinaryPath string
	Timeout    time.Duration
}

type helperResponse struct {
	OK     bool    `json:"ok"`
	Events []Event `json:"events"`
	Error  string  `json:"error"`
}

// ResolveBinary finds minitoo-calendar from an explicit path, beside the running executable, or on PATH.
func ResolveBinary(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err == nil {
			return configured, nil
		}
		return "", fmt.Errorf("configured calendar binary not found: %s", configured)
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "minitoo-calendar")
		if _, err := os.Stat(sibling); err == nil {
			return sibling, nil
		}
	}
	if p, err := exec.LookPath("minitoo-calendar"); err == nil {
		return p, nil
	}
	return "", errors.New("minitoo-calendar binary not found (run `make build` or set calendar_path)")
}

// FetchUpcoming queries Apple Calendar via minitoo-calendar for events within window.
func (h *HelperFetcher) FetchUpcoming(ctx context.Context, window time.Duration) ([]Event, error) {
	binPath, err := ResolveBinary(h.BinaryPath)
	if err != nil {
		return nil, err
	}
	timeout := h.Timeout
	if timeout <= 0 {
		// Allow enough time for the helper's 30s first-run macOS Calendar permission prompt.
		timeout = 35 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	secs := int(window.Seconds())
	if secs < 60 {
		secs = 60
	}
	cmd := exec.CommandContext(runCtx, binPath, "--window-seconds", strconv.Itoa(secs))
	out, runErr := cmd.Output()
	trimmed := strings.TrimSpace(string(out))
	if trimmed != "" {
		var resp helperResponse
		if err := json.Unmarshal([]byte(trimmed), &resp); err == nil {
			if !resp.OK {
				msg := resp.Error
				if msg == "" {
					msg = "calendar helper returned error"
				}
				return nil, errors.New(msg)
			}
			return resp.Events, nil
		}
	}
	if runErr != nil {
		return nil, fmt.Errorf("run %s: %w", binPath, runErr)
	}
	return nil, errors.New("calendar helper returned empty output")
}

// Watcher tracks seen event occurrences and returns newly due meetings.
type Watcher struct {
	leadTime  time.Duration
	gracePast time.Duration
	now       func() time.Time
	seen      map[string]time.Time
}

// NewWatcher creates a Watcher that triggers when an event is within leadTime of starting.
func NewWatcher(leadTime time.Duration, now func() time.Time) *Watcher {
	if leadTime <= 0 {
		leadTime = 1 * time.Minute
	}
	if now == nil {
		now = time.Now
	}
	return &Watcher{
		leadTime:  leadTime,
		gracePast: 1 * time.Minute,
		now:       now,
		seen:      make(map[string]time.Time),
	}
}

// Check evaluates fetched events and returns any newly due events (deduped by occurrence ID).
func (w *Watcher) Check(events []Event) []Event {
	now := w.now()
	w.pruneSeen(now)

	var due []Event
	for _, ev := range events {
		if ev.ID == "" {
			continue
		}
		if _, already := w.seen[ev.ID]; already {
			continue
		}
		until := ev.Start.Sub(now)
		// Trigger if starting within leadTime (e.g. <= 1m) and not already started more than gracePast ago.
		if until <= w.leadTime && until >= -w.gracePast {
			w.seen[ev.ID] = now
			due = append(due, ev)
		}
	}
	return due
}

func (w *Watcher) pruneSeen(now time.Time) {
	cutoff := now.Add(-24 * time.Hour)
	for id, seenAt := range w.seen {
		if seenAt.Before(cutoff) {
			delete(w.seen, id)
		}
	}
}
