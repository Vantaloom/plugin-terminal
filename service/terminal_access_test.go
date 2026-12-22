package service

import (
	"strings"
	"testing"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

// Which conversation may touch which terminal (L64).
func TestTerminalAccessRules(t *testing.T) {
	mine := &ptyv1.TerminalSessionInfo{Id: "t-mine", ConversationIds: []string{"c1"}}
	shared := &ptyv1.TerminalSessionInfo{Id: "t-shared", ConversationIds: []string{"c2", "c1"}}
	user := &ptyv1.TerminalSessionInfo{Id: "t-user"}
	other := &ptyv1.TerminalSessionInfo{Id: "t-other", ConversationIds: []string{"c2"}}

	for _, tc := range []struct {
		info           *ptyv1.TerminalSessionInfo
		use, close     bool
		refusalMention string
	}{
		{info: mine, use: true, close: true},
		{info: shared, use: true, close: false, refusalMention: "1 other conversation"},
		{info: user, use: false, close: false, refusalMention: "user's own terminal"},
		{info: other, use: false, close: false, refusalMention: "other conversations"},
	} {
		useErr := terminalAccessError(tc.info, "c1")
		closeErr := terminalCloseError(tc.info, "c1")
		if (useErr == nil) != tc.use || (closeErr == nil) != tc.close {
			t.Errorf("%s: use %v close %v", tc.info.Id, useErr, closeErr)
		}
		if tc.refusalMention != "" && (closeErr == nil || !strings.Contains(closeErr.Error(), tc.refusalMention)) {
			t.Errorf("%s: refusal %v should mention %q", tc.info.Id, closeErr, tc.refusalMention)
		}
	}
	if err := terminalAccessError(mine, " "); err == nil {
		t.Error("no conversation: refused")
	}

	listed, others := visibleTerminals([]*ptyv1.TerminalSessionInfo{mine, shared, user, other}, "c1")
	if len(listed) != 2 || listed[0] != mine || listed[1] != shared || others != 2 {
		t.Fatalf("visible: %v, others %d", listed, others)
	}
	if terminalSharedWith(shared, "c1") != 1 || terminalSharedWith(mine, "c1") != 0 {
		t.Fatal("sharedWith")
	}
}
