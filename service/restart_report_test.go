package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	acphostv1 "vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/acp_host/v1/acp_hostv1connect"
)

type wakeRecorder struct {
	acp_hostv1connect.AcpHostServiceClient
	mu    sync.Mutex
	wakes []*acphostv1.WakeConversationRequest
	fail  map[string]bool
}

func (w *wakeRecorder) WakeConversation(_ context.Context, req *connect.Request[acphostv1.WakeConversationRequest]) (*connect.Response[acphostv1.WakeConversationResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fail[req.Msg.GetConversationId()] {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("acp-host not ready"))
	}
	w.wakes = append(w.wakes, req.Msg)
	return connect.NewResponse(&acphostv1.WakeConversationResponse{Delivery: "woke"}), nil
}

// Background commands still running when the plugin (or Vantaloom) went down are reported to their agents when it
// starts again — once, and kept until the report got through (Claude Code: "The following background tasks were
// running and are now stopped … Re-create them if still needed.").
func TestBackgroundCommandsCutByARestartAreReported(t *testing.T) {
	dir := t.TempDir()
	before, err := openBackgroundBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	before.add(backgroundEntry{ConversationID: "c1", ShellID: "b1", Command: "npm run dev", Purpose: "dev server", StartedAtMs: 1})
	before.add(backgroundEntry{ConversationID: "c1", ShellID: "b2", Command: "go test ./..."})
	before.add(backgroundEntry{ConversationID: "c2", ShellID: "b3", Command: "ping -n 100 127.0.0.1"})
	before.add(backgroundEntry{ConversationID: "c2", ShellID: "b4", Command: "done already"})
	before.remove("b4") // exited before the restart: not reported

	// The restart: a new plugin process opens the ledger.
	book, err := openBackgroundBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	host := &wakeRecorder{fail: map[string]bool{"c2": true}}
	c := &CapabilityHandler{host: host, book: book}

	if err := c.ReportProcessesCutByRestart(context.Background()); err == nil {
		t.Fatal("a wake that failed must be reported as an error (retried later)")
	}
	if len(host.wakes) != 1 || host.wakes[0].GetConversationId() != "c1" {
		t.Fatalf("wakes = %+v", host.wakes)
	}
	text := host.wakes[0].GetText()
	for _, want := range []string{"were running and are now stopped", "b1 `npm run dev` (dev server)", "b2 `go test ./...`", "Re-create them if still needed."} {
		if !strings.Contains(text, want) {
			t.Fatalf("report text lacks %q:\n%s", want, text)
		}
	}
	if host.wakes[0].GetSource() != "background-process" {
		t.Fatalf("source = %q", host.wakes[0].GetSource())
	}

	host.fail = nil
	if err := c.ReportProcessesCutByRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(host.wakes) != 2 || host.wakes[1].GetConversationId() != "c2" || strings.Contains(host.wakes[1].GetText(), "done already") {
		t.Fatalf("second attempt wakes = %+v", host.wakes)
	}
	if err := c.ReportProcessesCutByRestart(context.Background()); err != nil || len(host.wakes) != 2 {
		t.Fatalf("reported twice: %d wakes, %v", len(host.wakes), err)
	}
	if again, _ := openBackgroundBook(dir); len(again.cutByConversation()) != 0 {
		t.Fatal("reported commands must leave the ledger")
	}
}
