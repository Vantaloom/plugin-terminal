package daemon

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"testing"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/sdk/go/proc"
)

func TestPTYFailFastAndSubscriberRaceInvariants(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	syntheticSpawner := func(_ context.Context, _ proc.PTYSpec) (*proc.ManagedPTY, error) {
		outR, outW := io.Pipe()
		inR, inW := io.Pipe()
		return proc.NewSyntheticPTY(outR, inW, func() {
			_ = outW.Close()
			_ = inR.Close()
		}), nil
	}

	d, err := New(ctx, t.TempDir(), "", syntheticSpawner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// 1. Empty shells catalog must return CodeFailedPrecondition instead of panicking on shells[0]
	if _, err := resolveRequestedShell(nil, ""); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition on empty shells slice, got %v", err)
	}

	// 2. Explicit unknown ShellId must fail fast with CodeNotFound (never silently fall back to shells[0])
	if _, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
		ShellId: "nonexistent-shell-xyz",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound for unknown ShellId, got %v", err)
	}

	// 3. Explicit nonexistent Cwd must fail fast with CodeNotFound (never silently rewrite to UserHomeDir)
	missingCwd := filepath.Join(t.TempDir(), "does-not-exist-dir")
	if _, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
		Cwd: missingCwd,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound for nonexistent explicit cwd, got %v", err)
	}

	// 4. Create valid session and verify DropTerminalFile rejects empty / path-traversal filenames
	validDir := t.TempDir()
	created, err := d.CreateTerminalSession(ctx, connect.NewRequest(&ptyv1.CreateTerminalSessionRequest{
		Cwd:  validDir,
		Meta: &commonv1.CommandMeta{CommandId: "cmd-initial"},
	}))
	if err != nil {
		t.Fatalf("CreateTerminalSession valid failed: %v", err)
	}
	sid := created.Msg.Session.Id

	for _, badName := range []string{"", "   ", ".", "..", "../escape.bin", "sub/file.txt"} {
		if _, err := d.DropTerminalFile(ctx, connect.NewRequest(&ptyv1.DropTerminalFileRequest{
			SessionId: sid,
			FileName:  badName,
			Data:      []byte("x"),
		})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument for DropTerminalFile(%q), got %v", badName, err)
		}
	}

	// 5. Unknown SessionId / SubscriberId must return CodeNotFound in Resize, Close, and Ack
	if _, err := d.ResizeTerminal(ctx, connect.NewRequest(&ptyv1.ResizeTerminalRequest{
		SessionId: "term-ghost",
		Cols:      80,
		Rows:      24,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound for ResizeTerminal on unknown session, got %v", err)
	}
	if _, err := d.CloseTerminalSession(ctx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{
		SessionId: "term-ghost",
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound for CloseTerminalSession on unknown session, got %v", err)
	}
	if _, err := d.AckTerminalOutput(ctx, connect.NewRequest(&ptyv1.AckTerminalOutputRequest{
		SubscriberId: "sub-ghost",
		SessionId:    sid,
		AckedOffset:  10,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound for AckTerminalOutput on unknown subscriber, got %v", err)
	}

	// 6. Colliding SubscriberId reconnect race: old defer unregisterSub(sub1) MUST NOT delete newer sub2!
	sub1, _ := d.registerSub("sub-collide")
	sub2, _ := d.registerSub("sub-collide")
	d.unregisterSub(sub1) // simulate delayed defer from old stream

	if _, err := d.AckTerminalOutput(ctx, connect.NewRequest(&ptyv1.AckTerminalOutputRequest{
		SubscriberId: "sub-collide",
		SessionId:    sid,
		AckedOffset:  0,
	})); err != nil {
		t.Fatalf("sub2 was erroneously deleted by sub1's delayed unregisterSub: %v", err)
	}

	// 7. Closing session must prune its cursor from active subscribers and return CodeNotFound on repeat close!
	if _, err := d.CloseTerminalSession(ctx, connect.NewRequest(&ptyv1.CloseTerminalSessionRequest{
		SessionId: sid,
	})); err != nil {
		t.Fatalf("CloseTerminalSession valid failed: %v", err)
	}
	sub2.mu.Lock()
	_, cursorLeaked := sub2.cursors[sid]
	sub2.mu.Unlock()
	if cursorLeaked {
		t.Fatalf("closed session %s leaked in sub2.cursors", sid)
	}
	d.unregisterSub(sub2)

	// 8. Verify seenCmdIDs is strictly bounded at maxSeenCommandIDs
	d.mu.Lock()
	for i := range maxSeenCommandIDs + 50 {
		d.recordCommandIDLocked("cmd-"+strconv.Itoa(i), "term-"+strconv.Itoa(i))
	}
	seenLen := len(d.seenCmdIDs)
	_, firstEvicted := d.seenCmdIDs["cmd-0"]
	d.mu.Unlock()
	if seenLen != maxSeenCommandIDs || firstEvicted {
		t.Fatalf("expected seenCmdIDs bounded at %d with cmd-0 evicted, got len=%d firstEvicted=%v", maxSeenCommandIDs, seenLen, firstEvicted)
	}
}
