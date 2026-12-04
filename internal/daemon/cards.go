package daemon

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

const (
	cardShowDelay = 500 * time.Millisecond
	cardMaxAge    = 10 * time.Minute
)

// pendingCard mirrors one Cursor approval card that may be on screen.
type pendingCard struct {
	id        string
	conv      string
	kind      string // "shell", "mcp", or ""
	command   string
	toolName  string
	timer     *time.Timer
	shown     bool
	createdAt time.Time
}

// convClearingEvents clear all pending cards for the conversation that sent them.
var convClearingEvents = map[string]bool{
	"beforeSubmitPrompt": true,
	"stop":               true,
	"sessionEnd":         true,
}

func cardKindForEvent(eventName string) string {
	switch eventName {
	case "beforeShellExecution", "afterShellExecution":
		return "shell"
	case "beforeMCPExecution", "afterMCPExecution":
		return "mcp"
	default:
		return ""
	}
}

func (d *Daemon) cardPending(ev protocol.HookEvent) {
	d.cardsMu.Lock()
	defer d.cardsMu.Unlock()

	d.cardSeq++
	c := &pendingCard{
		id:        fmt.Sprintf("card-%d", d.cardSeq),
		conv:      ev.ConversationID,
		kind:      cardKindForEvent(ev.HookEventName),
		command:   strings.TrimSpace(ev.Command),
		toolName:  strings.TrimSpace(ev.ToolName),
		createdAt: time.Now(),
	}
	workspace, label, model := ev.WorkspaceName(), ev.ApprovalLabel(), strings.TrimSpace(ev.Model)
	c.timer = time.AfterFunc(d.cardDelay, func() {
		d.cardsMu.Lock()
		live := false
		for _, other := range d.cards {
			if other == c {
				live = true
				break
			}
		}
		if live {
			c.shown = true
			d.tracker.PushApproval(c.id, c.conv, model, workspace, label)
		}
		d.cardsMu.Unlock()
		if live {
			d.notifyImmediate()
		}
	})
	d.cards = append(d.cards, c)
}

func (d *Daemon) clearCardsForEvent(ev protocol.HookEvent) bool {
	if convClearingEvents[ev.HookEventName] {
		return d.removeCards(func(c *pendingCard) bool { return c.conv == ev.ConversationID })
	}

	switch ev.HookEventName {
	case "afterShellExecution":
		cmd := strings.TrimSpace(ev.Command)
		if cmd != "" {
			if d.removeFirstCard(func(c *pendingCard) bool {
				return c.conv == ev.ConversationID && c.kind == "shell" && c.command == cmd
			}) {
				return true
			}
		}
		return d.removeFirstCard(func(c *pendingCard) bool {
			return c.conv == ev.ConversationID && c.kind == "shell"
		})

	case "afterMCPExecution":
		tool := strings.TrimSpace(ev.ToolName)
		if tool != "" {
			if d.removeFirstCard(func(c *pendingCard) bool {
				return c.conv == ev.ConversationID && c.kind == "mcp" && c.toolName == tool
			}) {
				return true
			}
		}
		return d.removeFirstCard(func(c *pendingCard) bool {
			return c.conv == ev.ConversationID && c.kind == "mcp"
		})

	case "postToolUse", "postToolUseFailure":
		tool := strings.TrimSpace(ev.ToolName)
		if tool == "" {
			return d.removeFirstCard(func(c *pendingCard) bool { return c.conv == ev.ConversationID })
		}
		if strings.EqualFold(tool, "shell") {
			return d.removeFirstCard(func(c *pendingCard) bool {
				return c.conv == ev.ConversationID && c.kind == "shell"
			})
		}
		return d.removeFirstCard(func(c *pendingCard) bool {
			return c.conv == ev.ConversationID && c.kind == "mcp" && c.toolName == tool
		})

	default:
		return false
	}
}

func (d *Daemon) expireCards() {
	cutoff := time.Now().Add(-cardMaxAge)
	d.removeCards(func(c *pendingCard) bool { return c.createdAt.Before(cutoff) })
}

func (d *Daemon) removeFirstCard(match func(*pendingCard) bool) bool {
	matched := false
	return d.removeCards(func(c *pendingCard) bool {
		if matched || !match(c) {
			return false
		}
		matched = true
		return true
	})
}

func (d *Daemon) removeCards(match func(*pendingCard) bool) bool {
	d.cardsMu.Lock()
	removedAny := false
	changed := false
	kept := d.cards[:0]
	for _, c := range d.cards {
		if !match(c) {
			kept = append(kept, c)
			continue
		}
		removedAny = true
		c.timer.Stop()
		if c.shown {
			d.tracker.PopApproval(c.id)
			changed = true
		}
	}
	d.cards = kept
	d.cardsMu.Unlock()
	if changed {
		d.notifyImmediate()
	}
	return removedAny
}

func (d *Daemon) hasShownCard() bool {
	d.cardsMu.Lock()
	defer d.cardsMu.Unlock()
	for _, c := range d.cards {
		if c.shown {
			return true
		}
	}
	return false
}

func (d *Daemon) resolveOldestShownCard() {
	d.cardsMu.Lock()
	var target *pendingCard
	for _, c := range d.cards {
		if c.shown {
			target = c
			break
		}
	}
	d.cardsMu.Unlock()
	if target != nil {
		d.removeCards(func(c *pendingCard) bool { return c == target })
	}
}

// decide dismisses the oldest visible approval alert on the MiniToo.
func (d *Daemon) decide(decision string) error {
	switch strings.ToLower(decision) {
	case "allow", "deny":
	default:
		return fmt.Errorf("invalid decision %q", decision)
	}
	if !d.hasShownCard() {
		return errors.New("no pending approval")
	}
	d.resolveOldestShownCard()
	return nil
}
