package service

import (
	"context"
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/sdk/go/config"
)

// Match the previous ledger against the resident daemon before reporting interrupted commands.

type backgroundEntry struct {
	CallerNode     string
	ConversationID string `json:"conversationId"`
	ShellID        string `json:"shellId"`
	Command        string `json:"command"`
	Purpose        string `json:"purpose,omitempty"`
	StartedAtMs    int64  `json:"startedAtMs"`
}

type backgroundLedger struct {
	// Running: background commands of this plugin process, by shell id.
	Running map[string]backgroundEntry `json:"running"`
	// Cut: commands a restart stopped, not yet reported to their agents.
	Cut []backgroundEntry `json:"cut,omitempty"`
}

// backgroundBook keeps the ledger. A nil book (tests without a data dir) records nothing.
type backgroundBook struct {
	store *config.Store[backgroundLedger]
}

// openBackgroundBook opens the ledger and moves what the previous process left running to Cut.
func openBackgroundBook(dataDir string) (*backgroundBook, error) {
	store, err := config.OpenStore(filepath.Join(dataDir, "terminal", "background-processes.json"), backgroundLedger{Running: map[string]backgroundEntry{}})
	if err != nil {
		return nil, err
	}
	if _, _, err := store.Update(0, func(cur backgroundLedger) (backgroundLedger, error) {
		cut := slices.Clone(cur.Cut)
		for _, id := range slices.Sorted(maps.Keys(cur.Running)) {
			cut = append(cut, cur.Running[id])
		}
		return backgroundLedger{Running: map[string]backgroundEntry{}, Cut: cut}, nil
	}); err != nil {
		return nil, err
	}
	return &backgroundBook{store: store}, nil
}

func (b *backgroundBook) add(e backgroundEntry) {
	if b == nil || strings.TrimSpace(e.ConversationID) == "" {
		return
	}
	b.update(func(cur backgroundLedger) backgroundLedger {
		running := maps.Clone(cur.Running)
		if running == nil {
			running = map[string]backgroundEntry{}
		}
		running[e.ShellID] = e
		cur.Running = running
		return cur
	})
}

func (b *backgroundBook) remove(shellID string) {
	if b == nil {
		return
	}
	b.update(func(cur backgroundLedger) backgroundLedger {
		if _, ok := cur.Running[shellID]; !ok {
			return cur
		}
		running := maps.Clone(cur.Running)
		delete(running, shellID)
		cur.Running = running
		return cur
	})
}

func (b *backgroundBook) update(fn func(backgroundLedger) backgroundLedger) {
	if _, _, err := b.store.Update(0, func(cur backgroundLedger) (backgroundLedger, error) { return fn(cur), nil }); err != nil {
		log.Printf("[terminal] background ledger: %v", err)
	}
}

// cutByConversation groups the commands a restart stopped by conversation.
func (b *backgroundBook) cutByConversation() map[string][]backgroundEntry {
	out := map[string][]backgroundEntry{}
	if b == nil {
		return out
	}
	cur, _ := b.store.Get()
	for _, e := range cur.Cut {
		out[e.ConversationID] = append(out[e.ConversationID], e)
	}
	return out
}

// forgetCut drops the reported commands of one conversation.
func (b *backgroundBook) forgetCut(convID string) {
	b.update(func(cur backgroundLedger) backgroundLedger {
		cur.Cut = slices.DeleteFunc(slices.Clone(cur.Cut), func(e backgroundEntry) bool { return e.ConversationID == convID })
		return cur
	})
}

// ReportProcessesCutByRestart leaves each agent a note of which background commands the restart stopped (no wake-up).
// A conversation whose wake fails keeps its entries for the next attempt.
func (c *CapabilityHandler) ReportProcessesCutByRestart(ctx context.Context) error {
	if c.book == nil || c.host == nil {
		return nil
	}
	var firstErr error
	for convID, entries := range c.book.cutByConversation() {
		wCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err := c.host.WakeConversation(wCtx, connect.NewRequest(&acphostv1.WakeConversationRequest{
			Meta:           &commonv1.CommandMeta{TargetNodeId: "local"},
			ConversationId: convID,
			Source:         "background-process",
			SourceLabel:    "后台命令随重启停止",
			Text:           describeCutByRestart(entries),
			Hold:           true, // after a restart nothing starts by itself: the agent hears it with its next turn
		}))
		cancel()
		if err != nil {
			if connect.CodeOf(err) == connect.CodeInvalidArgument || connect.CodeOf(err) == connect.CodeNotFound {
				log.Printf("[terminal] restart report for %s dropped: %v", convID, err) // the conversation is gone
				c.book.forgetCut(convID)
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("restart report for %s: %w", convID, err)
			}
			continue
		}
		c.book.forgetCut(convID)
	}
	return firstErr
}

// describeCutByRestart is the text the agent reads (English, like its other tool texts).
func describeCutByRestart(entries []backgroundEntry) string {
	var b strings.Builder
	b.WriteString("Vantaloom was restarted. The following background commands were running and are now stopped:\n")
	for _, e := range entries {
		line := fmt.Sprintf("- %s `%s`", e.ShellID, e.Command)
		if p := strings.TrimSpace(e.Purpose); p != "" {
			line += " (" + p + ")"
		}
		if e.StartedAtMs > 0 {
			line += ", started " + time.UnixMilli(e.StartedAtMs).Format("2006-01-02 15:04:05")
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("Re-create them if still needed.")
	return b.String()
}
