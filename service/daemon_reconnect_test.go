package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveDaemonSurvivesMissedProbeOnHandoff(t *testing.T) {
	var probes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probes.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	dir := t.TempDir()
	disc := ptyDiscovery{Addr: srv.Listener.Addr().String(), PID: os.Getpid()}
	raw, err := json.Marshal(disc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pty", "daemon.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	g := NewGateway(dir, filepath.Join(dir, "missing"))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	got, err := g.ensureDaemon(ctx)
	if err != nil || *got != disc || probes.Load() < 2 {
		t.Fatalf("reconnect = %v, %v (probes %d)", got, err, probes.Load())
	}

	srv.Close()
	g.fastDisc.Store(nil)
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if _, err := g.ensureDaemon(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unresponsive live daemon should wait for cancellation, got %v", err)
	}
}
