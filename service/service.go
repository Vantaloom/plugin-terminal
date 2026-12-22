// Package service is the plugin side of the terminals: it connects to the resident daemon (`vantaloom-pty`)
// over zero-buffering loopback `h2c` HTTP/2, launching the pre-built `vantaloom-pty` binary detached when absent.
package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"

	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/proc"
	"vantaloom.dev/sdk/go/transport"
)

type ptyDiscovery struct {
	Commands  bool
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"startedAt"`
}

// Gateway manages connection & auto-launch of the detached `vantaloom-pty` daemon.
type Gateway struct {
	dataDir   string
	program   string
	rpcCli    *http.Client
	healthCli *http.Client

	fastDisc       atomic.Pointer[ptyDiscovery]
	lastVerifiedNs atomic.Int64
	wakeMu         sync.Mutex
	cached         *ptyDiscovery
}

// NewGateway: dataDir holds the terminals, program is this program, which also has the role of the daemon.
func NewGateway(dataDir, program string) *Gateway {
	dialer := &net.Dialer{
		Timeout:   2 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	h2Tr := &http2.Transport{
		AllowHTTP:                  true,
		MaxReadFrameSize:           256 * 1024,
		StrictMaxConcurrentStreams: false,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}
	healthTr := &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Gateway{
		dataDir:   strings.TrimSpace(dataDir),
		program:   program,
		rpcCli:    &http.Client{Transport: h2Tr},
		healthCli: &http.Client{Transport: healthTr, Timeout: 250 * time.Millisecond},
	}
}

// A failed health probe can still identify a live daemon during kernel handoff.
func (g *Gateway) readHealthyDiscovery() (*ptyDiscovery, bool) {
	if strings.TrimSpace(g.dataDir) == "" {
		return nil, false
	}
	discPath := filepath.Join(g.dataDir, "pty", "daemon.json")
	raw, err := os.ReadFile(discPath)
	if err != nil {
		return nil, false
	}
	var disc ptyDiscovery
	if err := json.Unmarshal(raw, &disc); err != nil || disc.Addr == "" {
		return nil, false
	}
	return &disc, g.healthy(&disc)
}

func (g *Gateway) healthy(disc *ptyDiscovery) bool {
	resp, err := g.healthCli.Get("http://" + disc.Addr + "/healthz")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (g *Gateway) ensureDaemon(ctx context.Context) (*ptyDiscovery, error) {
	nowNs := time.Now().UnixNano()
	if fast := g.fastDisc.Load(); fast != nil && nowNs-g.lastVerifiedNs.Load() < int64(2*time.Second) {
		return fast, nil
	}

	g.wakeMu.Lock()
	defer g.wakeMu.Unlock()

	nowNs = time.Now().UnixNano()
	if fast := g.fastDisc.Load(); fast != nil && nowNs-g.lastVerifiedNs.Load() < int64(2*time.Second) {
		return fast, nil
	}

	// Never overwrite the endpoint of a live PTY just because it missed a
	// health check. A second daemon would detach all of its running shells.
	deadline := time.Now().Add(6 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		disc, healthy := g.readHealthyDiscovery()
		if disc == nil && g.cached != nil {
			disc = g.cached
			healthy = g.healthy(disc)
		}
		if healthy {
			g.cached = disc
			g.fastDisc.Store(disc)
			g.lastVerifiedNs.Store(time.Now().UnixNano())
			return disc, nil
		}
		g.fastDisc.Store(nil)
		if disc != nil {
			g.cached = disc
		}
		if g.cached == nil || !proc.Alive(g.cached.PID) {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("终端进程 %d 仍在运行，重新连接超时", g.cached.PID)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	exePath, err := daemonProgram(g.dataDir, g.program)
	if err != nil {
		return nil, err
	}

	if _, err := proc.StartDetached(proc.Spec{
		Path: exePath,
		Args: []string{"daemon", g.dataDir},
		Dir:  filepath.Dir(exePath),
		Env:  os.Environ(),
	}); err != nil {
		return nil, fmt.Errorf("launch detached vantaloom-pty: %w", err)
	}

	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if disc, ok := g.readHealthyDiscovery(); ok {
			g.cached = disc
			g.fastDisc.Store(disc)
			g.lastVerifiedNs.Store(time.Now().UnixNano())
			return disc, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
	return nil, errors.New("timed out waiting for detached vantaloom-pty daemon")
}

// errNoDaemon: the pty daemon is not running (and was not asked to start).
var errNoDaemon = errors.New("the terminal daemon (vantaloom-pty) is not running")

// terminalClient is a client of the pty daemon (its token on every call); start = launch it when it is not running.
func (g *Gateway) terminalClient(ctx context.Context, start bool) (ptyv1connect.TerminalSessionsServiceClient, error) {
	var disc *ptyDiscovery
	if start {
		d, err := g.ensureDaemon(ctx)
		if err != nil {
			return nil, err
		}
		disc = d
	} else {
		d, ok := g.runningDaemon()
		if !ok {
			return nil, errNoDaemon
		}
		disc = d
	}
	token := disc.Token
	withToken := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if token != "" {
				req.Header().Set("X-Vtl-Pty-Token", token)
			}
			return next(ctx, req)
		}
	})
	return ptyv1connect.NewTerminalSessionsServiceClient(g.rpcCli, "http://"+disc.Addr, connect.WithInterceptors(withToken)), nil
}

// runningDaemon is the daemon if one is running and healthy, without starting one.
func (g *Gateway) runningDaemon() (*ptyDiscovery, bool) {
	if fast := g.fastDisc.Load(); fast != nil && time.Now().UnixNano()-g.lastVerifiedNs.Load() < int64(2*time.Second) {
		return fast, true
	}
	return g.readHealthyDiscovery()
}

// WarmUpAsync launches the pre-built detached `vantaloom-pty` daemon in the background so opening
// the first terminal tab incurs zero daemon cold-start latency.
func (g *Gateway) WarmUpAsync(ctx context.Context) {
	go func() {
		_, _ = g.ensureDaemon(ctx)
	}()
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/vantaloom.pty.v1.TerminalSessionsService/") && r.URL.Path != "/rawstream/v1" {
		http.NotFound(w, r)
		return
	}
	disc, err := g.ensureDaemon(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		upConn, dErr := net.DialTimeout("tcp", disc.Addr, 2*time.Second)
		if dErr != nil {
			http.Error(w, dErr.Error(), http.StatusBadGateway)
			return
		}
		defer upConn.Close()

		clientConn, clientBuf, hErr := hj.Hijack()
		if hErr != nil {
			return
		}
		defer clientConn.Close()

		if disc.Token != "" {
			r.Header.Set("X-Vtl-Pty-Token", disc.Token)
		}
		r.Host = disc.Addr
		if wErr := r.Write(upConn); wErr != nil {
			return
		}
		if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
			buffered := make([]byte, clientBuf.Reader.Buffered())
			n, _ := clientBuf.Read(buffered)
			if n > 0 {
				_, _ = upConn.Write(buffered[:n])
			}
		}

		done := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(upConn, clientConn)
			_ = upConn.Close()
			done <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(clientConn, upConn)
			_ = clientConn.Close()
			done <- struct{}{}
		}()
		<-done
		return
	}

	targetURL := "http://" + disc.Addr + r.URL.RequestURI()
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	outReq.ContentLength = r.ContentLength
	outReq.Header = r.Header.Clone()
	if disc.Token != "" {
		outReq.Header.Set("X-Vtl-Pty-Token", disc.Token)
	}

	resp, err := g.rpcCli.Do(outReq)
	if err != nil {
		g.fastDisc.Store(nil)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	transport.ForwardResponse(w, resp)
}
