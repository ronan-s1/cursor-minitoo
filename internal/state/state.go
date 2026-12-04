package state

import (
	"strings"
	"sync"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

type pendingApproval struct {
	ID       string
	ToolName string
	DueAt    time.Time
}

// Session tracks the live state of a single Cursor conversation_id.
type Session struct {
	ID               string
	Mode             protocol.Mode
	Model            string
	Workspace        string
	LastTool         string
	Subagents        int
	UpdatedAt        time.Time
	DoneUntil        time.Time
	PendingApprovals []pendingApproval
}

type manualOverride struct {
	Mode         protocol.Mode
	Model        string
	Workspace    string
	Detail       string
	ActiveAgents int
	UpdatedAt    time.Time
	DoneUntil    time.Time
}

// Options configures a Tracker.
type Options struct {
	DoneTimeout  time.Duration
	StaleTTL     time.Duration
	ApproveDelay time.Duration
	Now          func() time.Time
}

// MeetingAlert represents an upcoming calendar meeting alert held until acknowledged.
type MeetingAlert struct {
	ID          string
	Title       string
	Calendar    string
	StartsAt    time.Time
	TriggeredAt time.Time
}

// Tracker aggregates multiple Cursor agent sessions into a single DisplaySnapshot.
type Tracker struct {
	mu           sync.Mutex
	doneTimeout  time.Duration
	staleTTL     time.Duration
	approveDelay time.Duration
	now          func() time.Time
	sessions     map[string]*Session
	meetings     []MeetingAlert
	manual       *manualOverride
	lastModel    string
}

// NewTracker creates a new session state tracker.
func NewTracker(opts Options) *Tracker {
	if opts.StaleTTL <= 0 {
		opts.StaleTTL = 5 * time.Minute
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Tracker{
		doneTimeout:  opts.DoneTimeout,
		staleTTL:     opts.StaleTTL,
		approveDelay: opts.ApproveDelay,
		now:          opts.Now,
		sessions:     make(map[string]*Session),
	}
}

func isApprovalTool(toolName string) bool {
	t := strings.ToLower(strings.TrimSpace(toolName))
	if t == "" {
		return false
	}
	return t == "shell" ||
		t == "askquestion" ||
		t == "calldynamictool" ||
		strings.HasPrefix(t, "mcp") ||
		strings.Contains(t, "mcp:")
}

func addPendingApproval(s *Session, toolUseID, toolName string, dueAt time.Time) {
	id := strings.TrimSpace(toolUseID)
	name := strings.TrimSpace(toolName)
	if id != "" {
		for i := range s.PendingApprovals {
			if s.PendingApprovals[i].ID == id {
				s.PendingApprovals[i].ToolName = name
				s.PendingApprovals[i].DueAt = dueAt
				return
			}
		}
	}
	s.PendingApprovals = append(s.PendingApprovals, pendingApproval{
		ID:       id,
		ToolName: name,
		DueAt:    dueAt,
	})
}

func removePendingApproval(s *Session, toolUseID, toolName string) {
	if len(s.PendingApprovals) == 0 {
		return
	}
	id := strings.TrimSpace(toolUseID)
	if id != "" {
		for i, p := range s.PendingApprovals {
			if p.ID == id {
				s.PendingApprovals = append(s.PendingApprovals[:i], s.PendingApprovals[i+1:]...)
				return
			}
		}
	}
	name := strings.TrimSpace(toolName)
	if name == "" || !isApprovalTool(name) {
		return
	}
	for i, p := range s.PendingApprovals {
		if id != "" && p.ID != "" {
			continue
		}
		if strings.EqualFold(p.ToolName, name) {
			s.PendingApprovals = append(s.PendingApprovals[:i], s.PendingApprovals[i+1:]...)
			return
		}
	}
}

func firstDueApproval(s *Session, now time.Time) (pendingApproval, bool) {
	for _, p := range s.PendingApprovals {
		if !now.Before(p.DueAt) {
			return p, true
		}
	}
	return pendingApproval{}, false
}

func syncApprovalMode(s *Session, now time.Time) {
	if p, ok := firstDueApproval(s, now); ok {
		s.Mode = protocol.ModeApprove
		if p.ToolName != "" {
			s.LastTool = p.ToolName
		}
		return
	}
	s.Mode = protocol.ModeWorking
}

// ApplyHook projects a Cursor hook event into the tracker and returns the new snapshot.
func (t *Tracker) ApplyHook(ev protocol.HookEvent) protocol.DisplaySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.pruneLocked(now)
	t.manual = nil

	id := strings.TrimSpace(ev.ConversationID)
	if id == "" {
		id = "default"
	}

	workspace := ev.WorkspaceName()
	model := strings.TrimSpace(ev.Model)
	eventName := strings.TrimSpace(ev.HookEventName)

	applyMeta := func(s *Session) {
		if workspace != "" {
			s.Workspace = workspace
		}
		if model != "" && (protocol.ModelFamily(model) != "" || s.Model == "") {
			s.Model = model
		}
		if protocol.ModelFamily(s.Model) != "" {
			t.lastModel = s.Model
		}
	}

	switch eventName {
	case "beforeSubmitPrompt":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		s.Mode = protocol.ModeWorking
		s.LastTool = ""
		s.Subagents = 0
		s.DoneUntil = time.Time{}
		s.PendingApprovals = nil
		s.UpdatedAt = now

	case "preToolUse":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		if ev.ToolName != "" {
			s.LastTool = ev.ToolName
		}
		s.DoneUntil = time.Time{}
		if t.approveDelay > 0 && isApprovalTool(ev.ToolName) {
			addPendingApproval(s, ev.ToolUseID, ev.ToolName, now.Add(t.approveDelay))
		}
		syncApprovalMode(s, now)
		s.UpdatedAt = now

	case "postToolUse":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		if ev.ToolName != "" {
			s.LastTool = ev.ToolName
		}
		s.DoneUntil = time.Time{}
		removePendingApproval(s, ev.ToolUseID, ev.ToolName)
		syncApprovalMode(s, now)
		s.UpdatedAt = now

	case "postToolUseFailure":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		s.Mode = protocol.ModeError
		if ev.ToolName != "" {
			s.LastTool = ev.ToolName
		}
		s.DoneUntil = time.Time{}
		removePendingApproval(s, ev.ToolUseID, ev.ToolName)
		s.UpdatedAt = now

	case "subagentStart":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		s.Mode = protocol.ModeWorking
		s.Subagents++
		s.DoneUntil = time.Time{}
		s.UpdatedAt = now

	case "subagentStop":
		s := t.getOrCreateLocked(id, now)
		applyMeta(s)
		if s.Subagents > 0 {
			s.Subagents--
		}
		if s.Mode == "" || s.Mode == protocol.ModeIdle {
			s.Mode = protocol.ModeWorking
		}
		s.UpdatedAt = now

	case "stop":
		status := strings.ToLower(strings.TrimSpace(ev.Status))
		if status == "error" || status == "aborted" || status == "failed" {
			s := t.getOrCreateLocked(id, now)
			applyMeta(s)
			s.Mode = protocol.ModeError
			s.Subagents = 0
			s.DoneUntil = time.Time{}
			s.PendingApprovals = nil
			s.UpdatedAt = now
		} else if t.doneTimeout > 0 {
			s := t.getOrCreateLocked(id, now)
			applyMeta(s)
			s.Mode = protocol.ModeDone
			s.Subagents = 0
			s.DoneUntil = now.Add(t.doneTimeout)
			s.PendingApprovals = nil
			s.UpdatedAt = now
		} else {
			delete(t.sessions, id)
		}

	case "sessionEnd":
		delete(t.sessions, id)

	default:
		if s, ok := t.sessions[id]; ok {
			applyMeta(s)
			s.UpdatedAt = now
		}
	}

	return t.snapshotLocked(now)
}

// SetMeeting queues a meeting alert (highest priority, held in FIFO order until Ack).
func (t *Tracker) SetMeeting(id, title, calendar string, startsAt time.Time) protocol.DisplaySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.manual = nil
	cleanID := strings.TrimSpace(id)
	if cleanID != "" {
		for _, m := range t.meetings {
			if m.ID == cleanID {
				return t.snapshotLocked(now)
			}
		}
	}
	t.meetings = append(t.meetings, MeetingAlert{
		ID:          cleanID,
		Title:       strings.TrimSpace(title),
		Calendar:    strings.TrimSpace(calendar),
		StartsAt:    startsAt,
		TriggeredAt: now,
	})
	return t.snapshotLocked(now)
}

// AckMeeting acknowledges only the active (front) meeting alert if one is queued.
// It returns the updated snapshot and whether a meeting was cleared.
func (t *Tracker) AckMeeting() (protocol.DisplaySnapshot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.pruneLocked(now)
	if len(t.meetings) == 0 {
		return t.snapshotLocked(now), false
	}
	t.meetings = t.meetings[1:]
	return t.snapshotLocked(now), true
}

// Ack clears the active meeting alert if any; otherwise it clears DONE, ERROR, and any manual override,
// preserving active WORKING sessions.
func (t *Tracker) Ack() protocol.DisplaySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.pruneLocked(now)
	if len(t.meetings) > 0 {
		t.meetings = t.meetings[1:]
		return t.snapshotLocked(now)
	}
	t.manual = nil

	ackedApproval := false
	for _, s := range t.sessions {
		if s.Mode == protocol.ModeApprove {
			s.Mode = protocol.ModeWorking
			remaining := s.PendingApprovals[:0]
			for _, p := range s.PendingApprovals {
				if now.Before(p.DueAt) {
					remaining = append(remaining, p)
				}
			}
			if len(remaining) == 0 {
				s.PendingApprovals = nil
			} else {
				s.PendingApprovals = remaining
			}
			ackedApproval = true
		}
	}
	if ackedApproval {
		return t.snapshotLocked(now)
	}

	for id, s := range t.sessions {
		if s.Mode == protocol.ModeDone || s.Mode == protocol.ModeError {
			delete(t.sessions, id)
		}
	}
	return t.snapshotLocked(now)
}

// SetManual sets an explicit display override (used by `minitoo send`).
func (t *Tracker) SetManual(mode protocol.Mode, model, workspace, detail string, activeAgents int) protocol.DisplaySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	if mode == protocol.ModeIdle {
		t.meetings = nil
		t.manual = nil
		t.sessions = make(map[string]*Session)
		if m := strings.TrimSpace(model); protocol.ModelFamily(m) != "" {
			t.lastModel = m
		}
		return t.snapshotLocked(now)
	}
	var doneUntil time.Time
	if mode == protocol.ModeDone && t.doneTimeout > 0 {
		doneUntil = now.Add(t.doneTimeout)
	}
	t.manual = &manualOverride{
		Mode:         mode,
		Model:        strings.TrimSpace(model),
		Workspace:    strings.TrimSpace(workspace),
		Detail:       strings.TrimSpace(detail),
		ActiveAgents: activeAgents,
		UpdatedAt:    now,
		DoneUntil:    doneUntil,
	}
	return t.snapshotLocked(now)
}

// Tick prunes stale sessions and expires DONE timers. It reports whether the snapshot changed.
func (t *Tracker) Tick() (protocol.DisplaySnapshot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	before := t.snapshotLocked(now).VisualKey()
	t.pruneLocked(now)
	after := t.snapshotLocked(now)
	return after, after.VisualKey() != before
}

// Snapshot returns the current aggregate display state.
func (t *Tracker) Snapshot() protocol.DisplaySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.pruneLocked(now)
	return t.snapshotLocked(now)
}

func (t *Tracker) getOrCreateLocked(id string, now time.Time) *Session {
	if s, ok := t.sessions[id]; ok {
		return s
	}
	s := &Session{
		ID:        id,
		Mode:      protocol.ModeIdle,
		UpdatedAt: now,
	}
	t.sessions[id] = s
	return s
}

func (t *Tracker) pruneLocked(now time.Time) {
	if t.manual != nil {
		if !t.manual.DoneUntil.IsZero() && !now.Before(t.manual.DoneUntil) {
			t.manual = nil
		}
	}
	for id, s := range t.sessions {
		if !s.DoneUntil.IsZero() && !now.Before(s.DoneUntil) {
			delete(t.sessions, id)
			continue
		}
		if t.staleTTL > 0 && now.Sub(s.UpdatedAt) >= t.staleTTL {
			delete(t.sessions, id)
			continue
		}
		if s.Mode == protocol.ModeWorking {
			if p, ok := firstDueApproval(s, now); ok {
				s.Mode = protocol.ModeApprove
				if p.ToolName != "" {
					s.LastTool = p.ToolName
				}
			}
		}
	}
}

func modePriority(m protocol.Mode) int {
	switch m {
	case protocol.ModeApprove:
		return 4
	case protocol.ModeError:
		return 3
	case protocol.ModeWorking:
		return 2
	case protocol.ModeDone:
		return 1
	default:
		return 0
	}
}

// snapshotLocked supplies the last known model for idle and meeting mascots.
func (t *Tracker) snapshotLocked(now time.Time) protocol.DisplaySnapshot {
	snap := t.buildSnapshotLocked(now)
	if (snap.Mode == protocol.ModeIdle || snap.Mode == protocol.ModeMeeting) && protocol.ModelFamily(snap.Model) == "" {
		snap.Model = t.lastModel
	}
	return snap
}

func (t *Tracker) buildSnapshotLocked(now time.Time) protocol.DisplaySnapshot {
	if len(t.meetings) > 0 {
		head := t.meetings[0]
		return protocol.DisplaySnapshot{
			Mode:         protocol.ModeMeeting,
			ActiveAgents: len(t.meetings),
			Sessions:     len(t.sessions),
			Workspace:    head.Calendar,
			Detail:       head.Title,
			MeetingStart: head.StartsAt,
			UpdatedAt:    head.TriggeredAt,
		}
	}

	if t.manual != nil {
		return protocol.DisplaySnapshot{
			Mode:         t.manual.Mode,
			Model:        t.manual.Model,
			ActiveAgents: t.manual.ActiveAgents,
			Sessions:     len(t.sessions),
			Workspace:    t.manual.Workspace,
			Detail:       t.manual.Detail,
			UpdatedAt:    t.manual.UpdatedAt,
		}
	}

	if len(t.sessions) == 0 {
		return protocol.DisplaySnapshot{
			Mode:      protocol.ModeIdle,
			UpdatedAt: now,
		}
	}

	bestMode := protocol.ModeIdle
	bestPrio := 0
	activeAgents := 0
	waitingAgents := 0
	var latestWin *Session
	var latestAny *Session

	for _, s := range t.sessions {
		if latestAny == nil || s.UpdatedAt.After(latestAny.UpdatedAt) {
			latestAny = s
		}
		if s.Mode == protocol.ModeWorking {
			activeAgents += 1 + s.Subagents
		} else if s.Mode == protocol.ModeApprove {
			waitingAgents++
		}
		prio := modePriority(s.Mode)
		if prio > bestPrio {
			bestPrio = prio
			bestMode = s.Mode
			latestWin = s
		} else if prio == bestPrio {
			if latestWin == nil || s.UpdatedAt.After(latestWin.UpdatedAt) {
				latestWin = s
			}
		}
	}

	if bestMode == protocol.ModeApprove {
		activeAgents = waitingAgents
	}

	workspace := ""
	detail := ""
	model := ""
	updatedAt := now
	if latestWin != nil {
		workspace = latestWin.Workspace
		detail = latestWin.LastTool
		model = latestWin.Model
		updatedAt = latestWin.UpdatedAt
	}
	if workspace == "" && latestAny != nil {
		workspace = latestAny.Workspace
	}

	return protocol.DisplaySnapshot{
		Mode:         bestMode,
		Model:        model,
		ActiveAgents: activeAgents,
		Sessions:     len(t.sessions),
		Workspace:    workspace,
		Detail:       detail,
		UpdatedAt:    updatedAt,
	}
}
