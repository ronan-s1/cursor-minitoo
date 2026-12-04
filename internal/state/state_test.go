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

func TestMeetingPriorityAboveErrorAndHeldUntilAck(t *testing.T) {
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
	tracker.ApplyHook(protocol.HookEvent{ConversationID: "c1", HookEventName: "postToolUseFailure", Model: "headless", ToolName: "Shell"})
	if snap := tracker.Snapshot(); snap.Mode != protocol.ModeError || snap.Model != "gemini-4-neon" {
		t.Fatalf("expected ERROR keeping gemini-4-neon over headless, got %+v", snap)
	}

	// Meeting alert must outrank ERROR.
	snap := tracker.SetMeeting("mtg-1@123", "Design Review", "Work", now.Add(1*time.Minute))
	if snap.Mode != protocol.ModeMeeting || snap.Detail != "Design Review" || snap.Workspace != "Work" {
		t.Fatalf("expected MEETING outranking ERROR, got %+v", snap)
	}

	// Must remain held across ticks until Ack.
	now = now.Add(3 * time.Minute)
	snap, changed := tracker.Tick()
	if changed || snap.Mode != protocol.ModeMeeting {
		t.Fatalf("expected MEETING to stay held until Ack, got changed=%v snap=%+v", changed, snap)
	}

	// Ack clears MEETING and falls back to remaining ERROR state.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeError {
		t.Fatalf("expected ERROR after acking meeting, got %+v", snap)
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

	tracker.ApplyHook(protocol.HookEvent{ConversationID: "c1", HookEventName: "beforeSubmitPrompt", WorkspaceRoots: []string{"/code/app"}})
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

	// Second Ack clears the last meeting and reveals WORKING underneath.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected WORKING after acking all meetings, got %+v", snap)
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

func TestIdleRemembersResolvedSessionModelAfterInterleaving(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout: 0,
		StaleTTL:    5 * time.Minute,
		Now:         func() time.Time { return now },
	})

	// Gemini session starts.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "gemini-conv",
		HookEventName:  "beforeSubmitPrompt",
		Model:          "gemini-4-neon",
	})

	// Claude session runs next.
	now = now.Add(1 * time.Second)
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "claude-conv",
		HookEventName:  "beforeSubmitPrompt",
		Model:          "claude-4.5-sonnet",
	})
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "claude-conv",
		HookEventName:  "sessionEnd",
	})

	// Gemini session resumes with an unrecognized model string ("headless").
	now = now.Add(1 * time.Second)
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "gemini-conv",
		HookEventName:  "preToolUse",
		Model:          "headless",
		ToolName:       "Shell",
	})

	// Gemini session ends -> IDLE should still show Gemini.
	now = now.Add(1 * time.Second)
	snap := tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "gemini-conv",
		HookEventName:  "sessionEnd",
	})
	if snap.Mode != protocol.ModeIdle {
		t.Fatalf("expected IDLE, got %+v", snap)
	}
	if got := protocol.ModelFamily(snap.Model); got != "gemini" {
		t.Fatalf("expected IDLE to remember gemini, got model=%q (family=%q)", snap.Model, got)
	}
}

func TestPendingApprovalDelayAndClearing(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout:  60 * time.Second,
		StaleTTL:     5 * time.Minute,
		ApproveDelay: 3 * time.Second,
		Now:          func() time.Time { return now },
	})

	// Non-approval tool (Read) never promotes to APPROVE.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Read",
		Model:          "gemini-4-neon",
	})
	now = now.Add(5 * time.Second)
	snap, changed := tracker.Tick()
	if changed || snap.Mode != protocol.ModeWorking {
		t.Fatalf("Read should stay WORKING, got changed=%v snap=%+v", changed, snap)
	}

	// Shell tool starts -> stays WORKING for < 3s.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		Model:          "gemini-4-neon",
	})
	now = now.Add(2 * time.Second)
	snap, changed = tracker.Tick()
	if changed || snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected WORKING before 3s delay, got changed=%v snap=%+v", changed, snap)
	}

	// After 3s -> promotes to APPROVE.
	now = now.Add(1 * time.Second)
	snap, changed = tracker.Tick()
	if !changed || snap.Mode != protocol.ModeApprove || snap.Detail != "Shell" || snap.ActiveAgents != 1 {
		t.Fatalf("expected APPROVE after 3s, got changed=%v snap=%+v", changed, snap)
	}

	// Ack dismisses APPROVE back to WORKING without dropping the session.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeWorking || snap.Sessions != 1 {
		t.Fatalf("expected WORKING after Ack, got %+v", snap)
	}

	// Another pending MCP tool promotes after 3s, then postToolUse clears it back to WORKING.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "MCP:conduit",
	})
	now = now.Add(3 * time.Second)
	snap, _ = tracker.Tick()
	if snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected APPROVE for MCP tool, got %+v", snap)
	}
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "MCP:conduit",
	})
	if snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected WORKING after postToolUse, got %+v", snap)
	}
}

func TestOverlappingToolCallsPreservePendingApproval(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout:  60 * time.Second,
		StaleTTL:     5 * time.Minute,
		ApproveDelay: 3 * time.Second,
		Now:          func() time.Time { return now },
	})

	// Shell starts and waits for approval.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		ToolUseID:      "call-shell",
	})

	// Parallel Read starts and finishes while Shell is still waiting.
	now = now.Add(1 * time.Second)
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Read",
		ToolUseID:      "call-read",
	})
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "Read",
		ToolUseID:      "call-read",
	})

	// At t+3s from Shell start, Shell still promotes to APPROVE.
	now = now.Add(2 * time.Second)
	snap, changed := tracker.Tick()
	if !changed || snap.Mode != protocol.ModeApprove || snap.Detail != "Shell" {
		t.Fatalf("expected APPROVE for Shell despite parallel Read, got changed=%v snap=%+v", changed, snap)
	}

	// Another Read finishing while APPROVE is active must not clear Shell's approval.
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "Read",
		ToolUseID:      "call-read-2",
	})
	if snap.Mode != protocol.ModeApprove || snap.Detail != "Shell" {
		t.Fatalf("expected APPROVE to stay active after unrelated postToolUse, got %+v", snap)
	}

	// Completing Shell clears it back to WORKING.
	snap = tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "Shell",
		ToolUseID:      "call-shell",
	})
	if snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected WORKING after Shell postToolUse, got %+v", snap)
	}
}

func TestAckApprovalPreservesHiddenError(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout:  60 * time.Second,
		StaleTTL:     5 * time.Minute,
		ApproveDelay: 3 * time.Second,
		Now:          func() time.Time { return now },
	})

	// Session A errors.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "err-conv",
		HookEventName:  "stop",
		Status:         "error",
		WorkspaceRoots: []string{"/code/repo-err"},
	})

	// Session B enters APPROVE (higher priority than ERROR).
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "approve-conv",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		WorkspaceRoots: []string{"/code/repo-ok"},
	})
	now = now.Add(3 * time.Second)
	snap, _ := tracker.Tick()
	if snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected APPROVE to outrank ERROR, got %+v", snap)
	}

	// First Ack clears APPROVE and reveals the hidden ERROR.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeError || snap.Workspace != "repo-err" {
		t.Fatalf("expected hidden ERROR to be revealed after acking APPROVE, got %+v", snap)
	}

	// Second Ack clears ERROR and reveals the still-WORKING session.
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeWorking || snap.Workspace != "repo-ok" {
		t.Fatalf("expected WORKING after second Ack, got %+v", snap)
	}
}

func TestDuplicateCompletionAndAckPreserveOtherApprovalCalls(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	tracker := NewTracker(Options{
		DoneTimeout:  60 * time.Second,
		StaleTTL:     5 * time.Minute,
		ApproveDelay: 3 * time.Second,
		Now:          func() time.Time { return now },
	})

	// Two Shell calls with distinct IDs start 2s apart.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		ToolUseID:      "shell-1",
	})
	now = now.Add(2 * time.Second)
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		ToolUseID:      "shell-2",
	})

	// shell-1 completes twice; the duplicate must NOT clear shell-2.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "Shell",
		ToolUseID:      "shell-1",
	})
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "postToolUse",
		ToolName:       "Shell",
		ToolUseID:      "shell-1",
	})

	// 3s after shell-2 started, shell-2 still promotes to APPROVE.
	now = now.Add(3 * time.Second)
	snap, _ := tracker.Tick()
	if snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected shell-2 to promote to APPROVE after duplicate shell-1 completion, got %+v", snap)
	}

	// While shell-2 is overdue, shell-3 starts (due in 3s). Acking shell-2 must keep shell-3 pending.
	tracker.ApplyHook(protocol.HookEvent{
		ConversationID: "c1",
		HookEventName:  "preToolUse",
		ToolName:       "Shell",
		ToolUseID:      "shell-3",
	})
	snap = tracker.Ack()
	if snap.Mode != protocol.ModeWorking {
		t.Fatalf("expected WORKING after acking overdue shell-2, got %+v", snap)
	}

	now = now.Add(3 * time.Second)
	snap, changed := tracker.Tick()
	if !changed || snap.Mode != protocol.ModeApprove {
		t.Fatalf("expected future shell-3 to promote to APPROVE after 3s, got changed=%v snap=%+v", changed, snap)
	}
}
