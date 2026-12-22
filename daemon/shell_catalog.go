package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"connectrpc.com/connect"
	"vantaloom.dev/sdk/go/harness"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
)

// RawStream fast-lane opcodes (`POST /rawstream/v1` between the plugin and the daemon):
const (
	RawOpInputP0   uint8 = 1 // Client -> Daemon: [2B idLen][sessionId][raw stdin bytes] (QosTier_P0_INTERACTIVE)
	RawOpAckWindow uint8 = 2 // Client -> Daemon: [2B idLen][sessionId][8B uint64 ackedOffset]
	RawOpOutput    uint8 = 3 // Daemon -> Client: [2B idLen][sessionId][8B uint64 endOffset][raw pty chunk]
	RawOpMetaEvent uint8 = 4 // Daemon -> Client: vtprotobuf-encoded `StreamTerminalEventsResponse`

	maxSeenCommandIDs = 1024
)

// EndpointDiscovery is written atomically to `<data-dir>/pty/daemon.json` by `vantaloom-pty`.
type EndpointDiscovery struct {
	Commands  bool
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"startedAt"`
}

func detectLocalShells() []*ptyv1.TerminalShellInfo {
	var out []*ptyv1.TerminalShellInfo
	if runtime.GOOS == "windows" {
		candidates := []struct {
			id      string
			label   string
			program string
			altPath string
		}{
			{"pwsh", "PowerShell 7", "pwsh", ""},
			{"powershell", "Windows PowerShell 5.1", "powershell", ""},
			{"cmd", "命令提示符", "cmd", ""},
			{"git-bash", "Git Bash", "bash", `C:\Program Files\Git\bin\bash.exe`},
			{"wsl", "WSL", "wsl", ""},
		}
		for _, c := range candidates {
			if _, err := exec.LookPath(c.program); err == nil {
				out = append(out, &ptyv1.TerminalShellInfo{Id: c.id, Label: c.label, Program: c.program})
			} else if c.altPath != "" {
				if _, sErr := os.Stat(c.altPath); sErr == nil {
					out = append(out, &ptyv1.TerminalShellInfo{Id: c.id, Label: c.label, Program: c.altPath})
				}
			}
		}
		return out
	}

	if runtime.GOOS == "android" {
		termuxBin := "/data/data/com.termux/files/usr/bin"
		for _, sh := range []struct{ id, label, path string }{
			{"zsh", "Zsh (Termux)", termuxBin + "/zsh"},
			{"bash", "Bash (Termux)", termuxBin + "/bash"},
			{"fish", "Fish (Termux)", termuxBin + "/fish"},
			{"sh", "Android Shell", "/system/bin/sh"},
		} {
			if _, err := os.Stat(sh.path); err == nil {
				out = append(out, &ptyv1.TerminalShellInfo{Id: sh.id, Label: sh.label, Program: sh.path})
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	for _, sh := range []struct{ id, label string }{
		{"zsh", "Zsh"},
		{"bash", "Bash"},
		{"fish", "Fish"},
		{"sh", "POSIX sh"},
	} {
		if _, err := exec.LookPath(sh.id); err == nil {
			out = append(out, &ptyv1.TerminalShellInfo{Id: sh.id, Label: sh.label, Program: sh.id})
		}
	}
	return out
}

func resolveRequestedShell(shells []*ptyv1.TerminalShellInfo, requestedID string) (*ptyv1.TerminalShellInfo, error) {
	if len(shells) == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("no interactive shells available on host"))
	}
	reqID := strings.TrimSpace(requestedID)
	if reqID == "" {
		return shells[0], nil
	}
	for _, sh := range shells {
		if sh.Id == reqID || sh.Program == reqID {
			return sh, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("shell not found: %s", reqID))
}

func resolveAndValidateCwd(requestedCwd string) (string, error) {
	trimmed := strings.TrimSpace(requestedCwd)
	if trimmed == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", connect.NewError(connect.CodeInternal, fmt.Errorf("failed resolving default working directory: %w", err))
		}
		return filepath.Clean(home), nil
	}
	clean := filepath.Clean(trimmed)
	st, err := os.Stat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", connect.NewError(connect.CodeNotFound, fmt.Errorf("working directory does not exist: %s", clean))
		}
		return "", connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid working directory %s: %w", clean, err))
	}
	if !st.IsDir() {
		return "", connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("working directory is not a directory: %s", clean))
	}
	return clean, nil
}

func shellLaunchSpec(shellID, program, initialCmd string) (exe string, args []string, baseLabel string) {
	exe = program
	baseLabel = filepath.Base(program)
	baseLabel = strings.TrimSuffix(baseLabel, ".exe")

	lower := strings.ToLower(baseLabel)
	switch {
	case lower == "pwsh" || lower == "powershell":
		args = []string{"-NoLogo"}
		if initialCmd != "" {
			args = append(args, "-NoExit", "-Command", initialCmd)
		}
	case lower == "cmd":
		if initialCmd != "" {
			args = []string{"/K", initialCmd}
		}
	case lower == "bash" || lower == "zsh" || lower == "sh" || lower == "fish":
		if initialCmd != "" {
			args = []string{"-c", initialCmd + "; exec " + exe}
		}
	default:
		if shellID != "" && initialCmd != "" {
			args = strings.Fields(initialCmd)
		}
	}
	return exe, args, baseLabel
}

func platformOSLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "darwin"
	case "linux", "android":
		return "linux"
	default:
		return "windows"
	}
}

func isSafeSessionID(s string) bool {
	if len(s) < 4 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func (d *Daemon) ListShells(_ context.Context, _ *connect.Request[ptyv1.ListShellsRequest]) (*connect.Response[ptyv1.ListShellsResponse], error) {
	return connect.NewResponse(&ptyv1.ListShellsResponse{
		Shells: detectLocalShells(),
	}), nil
}

func (d *Daemon) SetShutdownFunc(fn func()) {
	d.mu.Lock()
	d.shutdownFn = fn
	d.mu.Unlock()
}

func (d *Daemon) Handler(connectOpts ...connect.HandlerOption) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST "+harness.CommandPath, d.commands)
	mux.HandleFunc("POST /internal/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
		d.mu.RLock()
		fn := d.shutdownFn
		d.mu.RUnlock()
		go func() {
			d.Close()
			if fn != nil {
				fn()
			}
		}()
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":         true,
			"service":    "vantaloom-pty",
			"pid":        os.Getpid(),
			"goroutines": runtime.NumGoroutine(),
		})
	})
	mux.HandleFunc("GET /debug/runtime", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("gc") == "1" || r.URL.Query().Get("free") == "1" {
			runtime.GC()
			debug.FreeOSMemory()
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		d.mu.RLock()
		sessCount := len(d.sessions)
		subCount := len(d.subs)
		d.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                true,
			"service":           "vantaloom-pty",
			"pid":               os.Getpid(),
			"goroutines":        runtime.NumGoroutine(),
			"sessions":          sessCount,
			"subscribers":       subCount,
			"heapAllocBytes":    ms.HeapAlloc,
			"heapInuseBytes":    ms.HeapInuse,
			"heapIdleBytes":     ms.HeapIdle,
			"heapReleasedBytes": ms.HeapReleased,
			"heapSysBytes":      ms.HeapSys,
			"heapObjects":       ms.HeapObjects,
			"stackInuseBytes":   ms.StackInuse,
			"numGC":             ms.NumGC,
		})
	})
	mux.HandleFunc("POST /rawstream/v1", d.handleRawStreamFastLane)
	mux.Handle("/vantaloom.pty.v1.TerminalSessionsService/RawStreamWS", d.newWebSocketRawStreamHandler())
	p, h := ptyv1connect.NewTerminalSessionsServiceHandler(d, connectOpts...)
	mux.Handle(p, h)

	if d.authToken == "" {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/debug/runtime" && r.Header.Get("X-Vtl-Pty-Token") != d.authToken {
			http.Error(w, "unauthorized pty client", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
