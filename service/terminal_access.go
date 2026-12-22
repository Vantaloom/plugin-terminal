package service

import (
	"fmt"
	"slices"
	"strings"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

// Who may touch which interactive terminal through the agent terminal tools (L64; the user's rule replaces the three
// of the old client's terminal_access.go). A terminal belongs to a set of conversations (L62, the pty daemon keeps it):
//   - a conversation in that set may list, read and type into the terminal;
//   - closing ends it for everyone, so it is refused while other conversations use it too;
//   - a user terminal (empty set) and other conversations' terminals are not listed (only counted) and refused: only the
//     user adds a terminal to a conversation (dragging it in, or the "terminal's conversations" dialog) — the old
//     client's "attach, the user agrees" step. No tool claims a terminal for its conversation.
// Spec: docs/research/v3-roadmap-2026-12/L62-L64-terminals-should.md.

// terminalBelongsTo reports whether conversation conv may use the terminal.
func terminalBelongsTo(info *ptyv1.TerminalSessionInfo, conv string) bool {
	conv = strings.TrimSpace(conv)
	return conv != "" && slices.Contains(info.GetConversationIds(), conv)
}

// terminalSharedWith is how many other conversations the terminal also belongs to.
func terminalSharedWith(info *ptyv1.TerminalSessionInfo, conv string) int {
	n := 0
	for _, c := range info.GetConversationIds() {
		if c != conv {
			n++
		}
	}
	return n
}

// terminalAccessError is why conversation conv may not use the terminal, nil when it may.
func terminalAccessError(info *ptyv1.TerminalSessionInfo, conv string) error {
	if strings.TrimSpace(conv) == "" {
		return fmt.Errorf("terminal tools need a conversation")
	}
	if terminalBelongsTo(info, conv) {
		return nil
	}
	if len(info.GetConversationIds()) == 0 {
		return fmt.Errorf("terminal %s is the user's own terminal, not one of this conversation's: the user can give it to this conversation by dragging its tab into this conversation", info.GetId())
	}
	return fmt.Errorf("terminal %s belongs to other conversations, not this one: the user can add this conversation to it (right-click the terminal, \"terminal's conversations\")", info.GetId())
}

// terminalCloseError is why conversation conv may not close the terminal, nil when it may.
func terminalCloseError(info *ptyv1.TerminalSessionInfo, conv string) error {
	if err := terminalAccessError(info, conv); err != nil {
		return err
	}
	if others := terminalSharedWith(info, conv); others > 0 {
		return fmt.Errorf("terminal %s is also used by %d other conversation(s); closing it would end it for them too, so it stays open", info.GetId(), others)
	}
	return nil
}

// visibleTerminals splits the daemon's terminals into this conversation's and a count of the rest.
func visibleTerminals(all []*ptyv1.TerminalSessionInfo, conv string) (mine []*ptyv1.TerminalSessionInfo, others int) {
	for _, s := range all {
		if terminalBelongsTo(s, conv) {
			mine = append(mine, s)
		} else {
			others++
		}
	}
	return mine, others
}
