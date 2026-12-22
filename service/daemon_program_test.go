package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonRunsFromItsOwnCopy(t *testing.T) {
	dataDir, program := t.TempDir(), filepath.Join(t.TempDir(), "plugin.exe")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(program, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyOf := func(content string) string {
		t.Helper()
		out, err := daemonProgram(dataDir, program)
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(out); err != nil || string(raw) != content {
			t.Fatalf("%s holds %q, %v", out, raw, err)
		}
		if !strings.HasPrefix(out, filepath.Join(dataDir, "pty")) || !strings.Contains(filepath.Base(out), "vantaloom-pty") {
			t.Fatalf("copied to %s", out)
		}
		return out
	}
	write("one")
	first := copyOf("one")
	if again := copyOf("one"); again != first {
		t.Fatalf("the same build moved from %s to %s", first, again)
	}
	write("two")
	if second := copyOf("two"); second == first {
		t.Fatal("two builds share a file")
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("the copy of the earlier build is still there: %v", err)
	}
}

func TestMissingDaemonProgramIsSaid(t *testing.T) {
	gw := NewGateway(t.TempDir(), filepath.Join(t.TempDir(), "missing"))
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/sessions", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected legacy route %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/vantaloom.pty.v1.TerminalSessionsService/ListShells", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "vantaloom-pty") {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}
