package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

// Which conversations a terminal belongs to (L62 / L64): empty = a user terminal (the left rail's "Terminals"); otherwise
// an agent terminal, shown in those conversations' side panels and controllable by their agents. The daemon keeps the one
// copy (sessions.json, with the terminal); everyone else reads it from here. Spec:
// docs/research/v3-roadmap-2026-12/L62-L64-terminals-should.md.

// changeConversations applies a change to an ownership list: clear first, then remove, then add (blank ids skipped,
// no duplicates, order kept). The input is not modified.
func changeConversations(cur []string, clear bool, remove, add []string) []string {
	var out []string
	if !clear {
		for _, id := range cur {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	for _, id := range remove {
		id = strings.TrimSpace(id)
		out = slices.DeleteFunc(out, func(x string) bool { return x == id })
	}
	for _, id := range add {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// migrateLegacyOwner moves the single owner an older daemon persisted into the ownership list. Reports a change.
func migrateLegacyOwner(meta *persistedSession) bool {
	if meta.LegacyConversationID == "" {
		return false
	}
	meta.ConversationIDs = changeConversations(meta.ConversationIDs, false, nil, []string{meta.LegacyConversationID})
	meta.LegacyConversationID = ""
	return true
}

func (d *Daemon) UpdateTerminalConversations(_ context.Context, req *connect.Request[ptyv1.UpdateTerminalConversationsRequest]) (*connect.Response[ptyv1.UpdateTerminalConversationsResponse], error) {
	id := strings.TrimSpace(req.Msg.GetSessionId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("session_id is required"))
	}
	d.mu.RLock()
	ms, ok := d.sessions[id]
	d.mu.RUnlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("terminal session not found: %s", id))
	}
	ms.mu.Lock()
	next := changeConversations(ms.meta.ConversationIDs, req.Msg.GetClear(), req.Msg.GetRemoveConversationIds(), req.Msg.GetAddConversationIds())
	changed := !slices.Equal(next, ms.meta.ConversationIDs)
	ms.meta.ConversationIDs = next
	ms.mu.Unlock()

	info := ms.toProto()
	if changed {
		d.saveSessionsSnapshot()
		d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
			Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
			Session: info,
		})
	}
	return connect.NewResponse(&ptyv1.UpdateTerminalConversationsResponse{Session: info}), nil
}
