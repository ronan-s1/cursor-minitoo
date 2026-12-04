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

func TestMeetingPriorityAboveApproveAndHeldUntilAck(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 59, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	tracker.ApplyHook(protocol.HookEvent{ConversationID: "c1", HookEventName: "beforeSubmitPrompt", Model: "gemini-4-neon", WorkspaceRoots: []string{"/code/app"}})
	if snap := tracker.Snapshot(); snap.Model != "gemini-4-neon" {
		t.Fatalf("expected model gemini-4-neon, got %q", snap.Model)
	}
	// Placeholder model values like "headless" must not clobber a known session model.
	tracker.ApplyHook(protocol.HookEvent{ConversationID: "c1", HookEventName: "preToolUse", Model: "headless", ToolName: "Shell"})
	if snap := tracker.Snapshot(); snap.Model != "gemini-4-neon" {
		t.Fatalf("expected headless not to clobber gemini-4-neon, got %q", snap.Model)
	}
	tracker.PushApproval("card-1", "c1", "headless", "app", "CMD deploy")
	if snap := tracker.Snapshot(); snap.Mode != protocol.ModeApprove || snap.Model != "gemini-4-neon" {
		t.Fatalf("expected APPROVE inheriting session model over headless, got %+v", snap)
	}

	// Meeting alert must outrank APPROVE.
	snap := tracker.SetMeeting("mtg-1@123", "Design Review", "Work", now.Add(1*time.Minute))
	if snap.Mode != protocol.ModeMeeting || snap.Detail != "Design Review" || snap.Workspace != "Work" {
		t.Fatalf("expected MEETING outranking APPROVE, got %+v", snap)
	}

	// Must remain held across ticks until Ack.
	now = now.Add(3 * time.Minute)
	snap, changed := tracker.Tick()
	if changed || snap.Mode != protocol.ModeMeeting {
		t.Fatalf("expected MEETING to stay held until Ack, got changed=%v snap=%+v", changed, snap)
	}

	// Ack clears MEETING and falls back to remaining state.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected APPROVE after acking meeting, got %+v", snap)
	}
}

func TestMeetingQueueAdvancesInOrderOnAck(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 59, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	start1 := now.Add(1 * time.Minute)
	start2 := now.Add(2 * time.Minute)

	tracker.PushApproval("card-1", "c1", "", "app", "CMD deploy")
	snap := tracker.SetMeeting("mtg-1@1", "Design Review", "Work", start1)
	if snap.Mode != protocol.ModeMeeting || snap.Detail != "Design Review" || !snap.MeetingStart.Equal(start1) {
		t.Fatalf("expected first meeting, got %+v", snap)
	}

	// Second meeting queues behind the first instead of overwriting it.
	snap = tracker.SetMeeting("mtg-2@2", "1:1 Sync", "Work", start2)
	if snap.Mode != protocol.ModeMeeting || snap.Detail != "Design Review" || snap.ActiveAgents != 2 {
		t.Fatalf("expected first meeting still visible with queue len 2, got %+v", snap)
	}

	// Duplicate ID does not enqueue twice.
	snap = tracker.SetMeeting("mtg-2@2", "1:1 Sync", "Work", start2)
	if snap.ActiveAgents != 2 {
		t.Fatalf("expected duplicate meeting ID to be ignored, got %+v", snap)
	}

	// First Ack advances to the second meeting.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeMeeting || snap.Detail != "1:1 Sync" || !snap.MeetingStart.Equal(start2) || snap.ActiveAgents != 1 {
		t.Fatalf("expected second meeting after first ack, got %+v", snap)
	}

	// Second Ack clears the last meeting and reveals APPROVE underneath.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected APPROVE after acking all meetings, got %+v", snap)
	}
}

func TestWinningSessionDoesNotBorrowOtherSessionModel(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 60 * time.Second,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	// Session A enters ERROR without reporting a model.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "err-session",
		HookEventName:  "stop",
		Status:         "error",
		WorkspaceRoots: []string{"/code/repo-err"},
	})

	// Newer Session B is WORKING with Gemini.
	now = now.Add(2 * time.Second)
	snap := tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "work-session",
		HookEventName:  "beforeSubmitPrompt",
		Model:          "gemini-4-neon",
		WorkspaceRoots: []string{"/code/repo-work"},
	})

	if snap.Mode != protocol.ModeError {
		t.Fatalf("expected ERROR to win over WORKING, got %+v", snap)
	}
	if snap.Model != "" {
		t.Fatalf("expected winning ERROR session with no model to keep Model empty, got %q", snap.Model)
	}
}
