package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/transport"
)

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Run serves the terminals of one data directory until it is told to stop: the daemon role of the program. It outlives the
// plugin and the kernel, so the shells in it survive a restart and an update of both.
func Run(dataDir string) {
	token := randomHex(16)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := New(ctx, dataDir, token, nil)
	if err != nil {
		log.Fatalf("[vantaloom-pty] init failed: %v", err)
	}
	d.SetShutdownFunc(stop)
	defer d.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("[vantaloom-pty] listen failed: %v", err)
	}

	// Atomically publish `<data-dir>/pty/daemon.json` (`0600` owner-only) where the plugin looks for it.
	ptyDir := filepath.Join(dataDir, "pty")
	if err := os.MkdirAll(ptyDir, 0o700); err != nil {
		log.Fatalf("[vantaloom-pty] create the directory %s: %v", ptyDir, err)
	}
	disc := EndpointDiscovery{
		Commands:  true,
		Addr:      ln.Addr().String(),
		Token:     token,
		PID:       os.Getpid(),
		StartedAt: time.Now().UnixMilli(),
	}
	discBytes, err := json.MarshalIndent(disc, "", "  ")
	if err != nil {
		log.Fatalf("[vantaloom-pty] failed marshaling daemon discovery payload: %v", err)
	}
	finalFile := filepath.Join(ptyDir, "daemon.json")
	if err := config.WriteFileAtomic(finalFile, discBytes, 0o600); err != nil {
		log.Fatalf("[vantaloom-pty] failed publishing %s: %v", finalFile, err)
	}

	srv := &http.Server{
		Handler: h2c.NewHandler(d.Handler(transport.DefaultHandlerOptions()...), &http2.Server{
			MaxConcurrentStreams:         8192,
			MaxReadFrameSize:             256 * 1024,
			MaxUploadBufferPerConnection: 64 * 1024 * 1024,
			MaxUploadBufferPerStream:     16 * 1024 * 1024,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		sCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sCtx)
	}()

	_ = srv.Serve(ln)
}
