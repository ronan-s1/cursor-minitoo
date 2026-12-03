package state

import (
	"testing"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

func TestHookLifecycleAndDoneTimeout(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	snap := tracker.Snapshot()
	if snap.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE, got %s", snap.Mode)
	}

	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "conv-1",
		HookEventName:  "beforeSubmitPrompt",
		WorkspaceRoots: []string{"/Users/ronan/code/personal/cursor-minitoo"},
	})
	if snap.Mode != protocol.ModeWorking || snap.ActiveAgents != 1 || snap.Workspace != "cursor-minitoo" {
		t.Fatalf("unexpected working snapshot: %+v", snap)
	}

	now = now.Add(2 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "conv-1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
	})
	if snap.Mode != protocol.ModeWorking || snap.Detail != "Shell" {
		t.Fatalf("unexpected preToolUse snapshot: %+v", snap)
	}

	now = now.Add(3 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "conv-1",
		HookEventName:  "stop",
		Status:         "completed",
	})
	if snap.Mode != protocol.ModeDone || snap.ActiveAgents != 0 {
		t.Fatalf("expected DONE, got %+v", snap)
	}

	// Still DONE after 30s.
	now = now.Add(30 * time.Second)
	snap, changed := tracker.Tick()
	if changed || snap.Mode != protocol.ModeDone {
		t.Fatalf("expected still DONE, got changed=%v snap=%+v", changed, snap)
	}

	// Expires back to IDLE at 60s.
	now = now.Add(30 * time.Second)
	snap, changed = tracker.Tick()
	if !changed || snap.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE after DONE timeout, got changed=%v snap=%+v", changed, snap)
	}
}

func TestMultiAgentPriorityAndAck(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	// Session A finishes -> DONE.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "a",
		HookEventName:  "beforeSubmitPrompt",
		WorkspaceRoots: []string{"/code/repo-a"},
	})
	snap := tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "a",
		HookEventName:  "stop",
		Status:         "completed",
	})
	if snap.Mode != protocol.ModeDone {
		t.Fatalf("expected DONE, got %s", snap.Mode)
	}

	// Session B starts -> WORKING overrides DONE.
	now = now.Add(1 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "b",
		HookEventName:  "beforeSubmitPrompt",
		WorkspaceRoots: []string{"/code/repo-b"},
	})
	if snap.Mode != protocol.ModeWorking || snap.Workspace != "repo-b" || snap.ActiveAgents != 1 {
		t.Fatalf("expected WORKING from repo-b, got %+v", snap)
	}

	// Session B spawns a subagent -> ActiveAgents = 2.
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "b",
		HookEventName:  "subagentStart",
	})
	if snap.ActiveAgents != 2 {
		t.Fatalf("expected 2 active agents with subagent, got %d", snap.ActiveAgents)
	}
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "b",
		HookEventName:  "subagentStop",
	})
	if snap.ActiveAgents != 1 {
		t.Fatalf("expected 1 active agent after subagentStop, got %d", snap.ActiveAgents)
	}

	// Session C errors -> ERROR overrides WORKING.
	now = now.Add(1 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c",
		HookEventName:  "postToolUseFailure",
		WorkspaceRoots: []string{"/code/repo-c"},
		ToolName:       "Shell",
	})
	if snap.Mode != protocol.ModeError || snap.Workspace != "repo-c" {
		t.Fatalf("expected ERROR from repo-c, got %+v", snap)
	}

	// Transient tool failure auto-clears if Session C proceeds with preToolUse.
	now = now.Add(1 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c",
		HookEventName:  "preToolUse",
		ToolName:       "Read",
	})
	if snap.Mode != protocol.ModeWorking || snap.ActiveAgents != 2 {
		t.Fatalf("expected auto-recovery to WORKING (2 active), got %+v", snap)
	}

	// Session C stops with error -> sticky ERROR.
	now = now.Add(1 * time.Second)
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c",
		HookEventName:  "stop",
		Status:         "error",
	})
	if snap.Mode != protocol.ModeError {
		t.Fatalf("expected sticky ERROR, got %+v", snap)
	}

	// Ack clears ERROR (c) and DONE (a), leaving WORKING (b).
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeWorking || snap.Workspace != "repo-b" || snap.ActiveAgents != 1 {
		t.Fatalf("expected ack to leave only working session b, got %+v", snap)
	}

	// sessionEnd removes b -> IDLE.
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "b",
		HookEventName:  "sessionEnd",
	})
	if snap.Mode != protocol.ModeIdle || snap.Sessions != 0 {
		t.Fatalf("expected IDLE after sessionEnd, got %+v", snap)
	}
}

func TestStaleSessionEviction(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "stuck",
		HookEventName:  "beforeSubmitPrompt",
		WorkspaceRoots: []string{"/code/stuck-repo"},
	})

	now = now.Add(4*time.Minute + 59*time.Second)
	snap, changed := tracker.Tick()
	if changed || snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected still WORKING before 5m TTL, got changed=%v snap=%+v", changed, snap)
	}

	now = now.Add(1 * time.Second)
	snap, changed = tracker.Tick()
	if !changed || snap.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE after 5m stale TTL, got changed=%v snap=%+v", changed, snap)
	}
}
