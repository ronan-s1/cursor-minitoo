package protocol

import (
	"path/filepath"
	"strings"
	"time"
)

// Mode represents the four display states rendered on the MiniToo.
type Mode string

const (
	ModeIdle    Mode = "IDLE"
	ModeWorking Mode = "WORKING"
	ModeDone    Mode = "DONE"
	ModeError   Mode = "ERROR"
	ModeApprove Mode = "APPROVE"
	ModeMeeting Mode = "MEETING"
)

// ParseMode normalizes a mode string (case-insensitive).
func ParseMode(s string) (Mode, bool) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "IDLE":
		return ModeIdle, true
	case "WORKING":
		return ModeWorking, true
	case "DONE":
		return ModeDone, true
	case "ERROR":
		return ModeError, true
	case "APPROVE":
		return ModeApprove, true
	case "MEETING":
		return ModeMeeting, true
	default:
		return "", false
	}
}

// HookEvent is the JSON payload piped to stdin by Cursor agent hooks.
type HookEvent struct {
	ConversationID string   `json:"conversation_id"`
	GenerationID   string   `json:"generation_id,omitempty"`
	HookEventName  string   `json:"hook_event_name"`
	Model          string   `json:"model,omitempty"`
	WorkspaceRoots []string `json:"workspace_roots,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	ToolName       string   `json:"tool_name,omitempty"`
	Command        string   `json:"command,omitempty"`
	Status         string   `json:"status,omitempty"`
	SubagentID     string   `json:"subagent_id,omitempty"`
	SubagentType   string   `json:"subagent_type,omitempty"`
	Error          string   `json:"error,omitempty"`
	Reason         string   `json:"reason,omitempty"`
}

// ModelFamily maps a raw model identifier (e.g. "gemini-2.5-pro", "claude-4.5-sonnet",
// "grok-4", "gpt-5.2", "composer-2") to a canonical mascot family.
func ModelFamily(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ""
	}
	switch {
	case strings.Contains(m, "claude") || strings.Contains(m, "sonnet") || strings.Contains(m, "opus") || strings.Contains(m, "haiku") || strings.Contains(m, "fable"):
		return "claude"
	case strings.Contains(m, "gemini"):
		return "gemini"
	case strings.Contains(m, "grok"):
		return "grok"
	case strings.Contains(m, "gpt") || strings.Contains(m, "openai") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4"):
		return "gpt"
	case strings.Contains(m, "muse"):
		return "muse"
	case strings.Contains(m, "kimi") || strings.Contains(m, "moonshot"):
		return "kimi"
	case strings.Contains(m, "glm") || strings.Contains(m, "zhipu"):
		return "glm"
	case strings.Contains(m, "composer") || strings.Contains(m, "cursor"):
		return "cursor"
	default:
		return ""
	}
}

// ApprovalLabel returns a short display label describing what is being approved.
func (e HookEvent) ApprovalLabel() string {
	if cmd := strings.TrimSpace(e.Command); cmd != "" {
		return "CMD " + cmd
	}
	if tool := strings.TrimSpace(e.ToolName); tool != "" {
		return tool
	}
	if ev := strings.TrimSpace(e.HookEventName); ev != "" {
		return ev
	}
	return "ACTION"
}

// WorkspaceName returns a short display label for the workspace or repo.
func (e HookEvent) WorkspaceName() string {
	for _, root := range e.WorkspaceRoots {
		cleaned := strings.TrimSpace(root)
		if cleaned != "" {
			base := filepath.Base(cleaned)
			if base != "" && base != "." && base != "/" {
				return base
			}
		}
	}
	if cleaned := strings.TrimSpace(e.Cwd); cleaned != "" {
		base := filepath.Base(cleaned)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	return ""
}

// RequestType identifies a daemon Unix socket RPC message.
type RequestType string

const (
	RequestHook            RequestType = "hook"
	RequestAck             RequestType = "ack"
	RequestStatus          RequestType = "status"
	RequestSend            RequestType = "send"
	RequestShutdown        RequestType = "shutdown"
	RequestCardPending     RequestType = "card_pending"
	RequestApproveDecision RequestType = "approve_decision"
)

// Request is an NDJSON request sent over the daemon Unix socket.
type Request struct {
	Type        RequestType `json:"type"`
	Hook        *HookEvent  `json:"hook,omitempty"`
	Mode        Mode        `json:"mode,omitempty"`
	Model       string      `json:"model,omitempty"`
	Workspace   string      `json:"workspace,omitempty"`
	ActiveCount int         `json:"active_count,omitempty"`
	Detail      string      `json:"detail,omitempty"`
	Decision    string      `json:"decision,omitempty"`
}

// DisplaySnapshot is the aggregate state rendered on the MiniToo.
type DisplaySnapshot struct {
	Mode         Mode      `json:"mode"`
	Model        string    `json:"model,omitempty"`
	ActiveAgents int       `json:"active_agents"`
	Sessions     int       `json:"sessions"`
	Workspace    string    `json:"workspace,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	MeetingStart time.Time `json:"meeting_start,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
	Connected    bool      `json:"connected"`
	DryRun       bool      `json:"dry_run"`
}

// VisualKey returns a comparable key covering only fields that affect rendered pixels.
func (s DisplaySnapshot) VisualKey() string {
	key := string(s.Mode) + "|" + ModelFamily(s.Model) + "|" + strings.ToUpper(s.Workspace) + "|" + strings.ToUpper(s.Detail) + "|" + itoa(s.ActiveAgents)
	if !s.MeetingStart.IsZero() {
		key += "|" + s.MeetingStart.UTC().Format(time.RFC3339)
	}
	return key
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Response is an NDJSON response returned by the daemon Unix socket.
type Response struct {
	OK       bool             `json:"ok"`
	Error    string           `json:"error,omitempty"`
	Decision string           `json:"decision,omitempty"`
	Snapshot *DisplaySnapshot `json:"snapshot,omitempty"`
}
