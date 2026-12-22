package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
)

func TestChangeConversationsClearsRemovesThenAddsWithoutDuplicates(t *testing.T) {
	cases := []struct {
		name        string
		cur         []string
		clear       bool
		remove, add []string
		want        []string
	}{
		{name: "add to a user terminal", add: []string{"c1"}, want: []string{"c1"}},
		{name: "a second conversation keeps the first", cur: []string{"c1"}, add: []string{"c2", "c1"}, want: []string{"c1", "c2"}},
		{name: "leave one", cur: []string{"c1", "c2"}, remove: []string{"c1"}, want: []string{"c2"}},
		{name: "clear = user terminal", cur: []string{"c1", "c2"}, clear: true, want: nil},
		{name: "clear then add = move", cur: []string{"c1"}, clear: true, add: []string{"c3"}, want: []string{"c3"}},
		{name: "blank ids are ignored", cur: []string{" ", "c1"}, add: []string{"", "  "}, want: []string{"c1"}},
		{name: "removing the last = user terminal", cur: []string{"c1"}, remove: []string{"c1"}, want: nil},
	}
	for _, tc := range cases {
		cur := slices.Clone(tc.cur)
		got := changeConversations(cur, tc.clear, tc.remove, tc.add)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		if !slices.Equal(cur, tc.cur) {
			t.Errorf("%s: the input was modified: %v", tc.name, cur)
		}
	}
}

// writeSessions writes a sessions.json the way an older daemon did (single conversationId).
func writeSessions(t *testing.T, dataDir string, sessions map[string]map[string]any) {
	t.Helper()
	order := make([]string, 0, len(sessions))
	for id := range sessions {
		order = append(order, id)
	}
	slices.Sort(order)
	raw, err := json.Marshal(map[string]any{
		"revision": 1, "updatedAtUnixMs": 1,
		"data": map[string]any{"order": order, "sessions": sessions},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(dataDir, "pty")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An older daemon's single owner becomes the ownership list at boot and is written back in the new form.
func TestBootMigratesTheSingleOwner(t *testing.T) {
	dataDir := t.TempDir()
	writeSessions(t, dataDir, map[string]map[string]any{
		"term-a": {"id": "term-a", "conversationId": "conv-1", "status": 2, "generation": 1},
		"term-b": {"id": "term-b", "conversationId": "", "status": 2, "generation": 1},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := New(ctx, dataDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	res, err := d.ListTerminalSessions(ctx, connect.NewRequest(&ptyv1.ListTerminalSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, s := range res.Msg.Sessions {
		got[s.Id] = s.ConversationIds
	}
	if !slices.Equal(got["term-a"], []string{"conv-1"}) || len(got["term-b"]) != 0 {
		t.Fatalf("owners after boot: %v", got)
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "pty", "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"conversationId"`) || !strings.Contains(string(raw), `"conversationIds"`) {
		t.Fatalf("sessions.json not rewritten in the new form:\n%s", raw)
	}
}

// Ownership changes are saved with the terminal and broadcast to every window.
func TestUpdateTerminalConversationsPersistsAndBroadcasts(t *testing.T) {
	dataDir := t.TempDir()
	writeSessions(t, dataDir, map[string]map[string]any{
		"term-a": {"id": "term-a", "conversationIds": []string{"conv-1"}, "status": 2, "generation": 1},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := New(ctx, dataDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := d.registerSub("test-sub")

	update := func(req *ptyv1.UpdateTerminalConversationsRequest) []string {
		t.Helper()
		req.SessionId = "term-a"
		res, err := d.UpdateTerminalConversations(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Session.ConversationIds
	}
	if got := update(&ptyv1.UpdateTerminalConversationsRequest{AddConversationIds: []string{"conv-2"}}); !slices.Equal(got, []string{"conv-1", "conv-2"}) {
		t.Fatalf("after add: %v", got)
	}
	if got := update(&ptyv1.UpdateTerminalConversationsRequest{RemoveConversationIds: []string{"conv-1"}}); !slices.Equal(got, []string{"conv-2"}) {
		t.Fatalf("after remove: %v", got)
	}
	if got := update(&ptyv1.UpdateTerminalConversationsRequest{Clear: true}); len(got) != 0 {
		t.Fatalf("after clear: %v", got)
	}
	if got := update(&ptyv1.UpdateTerminalConversationsRequest{AddConversationIds: []string{"conv-3"}}); !slices.Equal(got, []string{"conv-3"}) {
		t.Fatalf("after re-add: %v", got)
	}
	upserts := 0
	for len(sub.metaCh) > 0 {
		if ev := <-sub.metaCh; ev.Kind == ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT && ev.Session.GetId() == "term-a" {
			upserts++
		}
	}
	if upserts != 4 {
		t.Fatalf("broadcast %d upserts, want 4", upserts)
	}
	d.Close()

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	d2, err := New(ctx2, dataDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	res, err := d2.GetTerminalScreen(ctx2, connect.NewRequest(&ptyv1.GetTerminalScreenRequest{SessionId: "term-a", OffsetOnly: true}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Msg.Session.ConversationIds, []string{"conv-3"}) || len(res.Msg.Screen) != 0 || res.Msg.Cols == 0 {
		t.Fatalf("after restart: owners %v, screen %d bytes, cols %d", res.Msg.Session.ConversationIds, len(res.Msg.Screen), res.Msg.Cols)
	}

	if _, err := d2.UpdateTerminalConversations(ctx2, connect.NewRequest(&ptyv1.UpdateTerminalConversationsRequest{SessionId: "nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown terminal: %v", err)
	}
}
