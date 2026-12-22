package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ptyv1 "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/harness"
	"vantaloom.dev/sdk/go/node"
	"vantaloom.dev/sdk/go/proc"
)

type persistedSession struct {
	ID string `json:"id"`
	// ConversationIDs: the conversations the terminal belongs to (L62); empty = a user terminal.
	ConversationIDs []string `json:"conversationIds,omitempty"`
	// LegacyConversationID is the single owner older daemons wrote; read once at boot into ConversationIDs
	// (terminal_conversations.go), never written again.
	LegacyConversationID string `json:"conversationId,omitempty"`
	Name                 string `json:"name,omitempty"`
	AutoName             string `json:"autoName"`
	Cwd                  string `json:"cwd"`
	Shell                string `json:"shell"`
	ShellID              string `json:"shellId"`
	Machine              string `json:"machine,omitempty"`
	MachineName          string `json:"machineName,omitempty"`
	Command              string `json:"command,omitempty"`
	FirstCommand         string `json:"firstCommand,omitempty"`
	Status               int32  `json:"status"`
	ExitCode             int32  `json:"exitCode"`
	HasExitCode          bool   `json:"hasExitCode"`
	OS                   string `json:"os"`
	Generation           uint32 `json:"generation"`
}

type persistedStore struct {
	Order    []string                    `json:"order"`
	Sessions map[string]persistedSession `json:"sessions"`
}

// CustomSpawner allows injecting a deterministic 100 MB/s synthetic PTY flood generator in Go `-race` tests!
type CustomSpawner func(ctx context.Context, spec proc.PTYSpec) (*proc.ManagedPTY, error)

type managedSession struct {
	mu          sync.Mutex
	nodeID      string
	meta        persistedSession
	ring        *RingScreen
	vt          VTScanner
	pty         *proc.ManagedPTY
	cols        uint16
	rows        uint16
	inputLine   []byte
	prefilled   bool
	dirtyScreen atomic.Bool
}

func (ms *managedSession) toProto() *ptyv1.TerminalSessionInfo {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	machine := strings.TrimSpace(ms.meta.Machine)
	if (machine == "" || machine == node.LocalID) && ms.nodeID != "" {
		machine = ms.nodeID
	}
	return &ptyv1.TerminalSessionInfo{
		Id:              ms.meta.ID,
		ConversationIds: slices.Clone(ms.meta.ConversationIDs),
		Name:            ms.meta.Name,
		AutoName:        ms.meta.AutoName,
		Cwd:             ms.meta.Cwd,
		Shell:           ms.meta.Shell,
		Machine:         machine,
		MachineName:     ms.meta.MachineName,
		Command:         ms.meta.Command,
		FirstCommand:    ms.meta.FirstCommand,
		Status:          ptyv1.TerminalRunStatus(ms.meta.Status),
		ExitCode:        ms.meta.ExitCode,
		HasExitCode:     ms.meta.HasExitCode,
		Os:              ms.meta.OS,
		Generation:      ms.meta.Generation,
	}
}

// Daemon hosts independent resident PTY sessions, surviving restarts of the kernel and of the plugin.
type Daemon struct {
	ptyv1connect.UnimplementedTerminalSessionsServiceHandler

	rootCtx    context.Context
	rootCancel context.CancelFunc
	nodeID     string
	dataDir    string
	screensDir string
	dropsDir   string
	authToken  string
	spawner    CustomSpawner
	store      *config.Store[persistedStore]
	commands   *harness.CommandHost
	shutdownFn func()

	mu           sync.RWMutex
	pumpWg       sync.WaitGroup
	idSeq        atomic.Uint64
	order        []string
	sessions     map[string]*managedSession
	subs         map[string]*subscriber
	seenCmdIDs   map[string]string
	seenCmdOrder []string
}

func resolveDaemonNodeID(dataDir string) string {
	if envID := strings.TrimSpace(os.Getenv("VTL_NODE_ID")); envID != "" {
		return envID
	}
	if loaded, err := node.LoadOrInitNodeID(dataDir); err == nil && loaded != "" {
		return loaded
	}
	return node.LocalID
}

func (d *Daemon) effectiveMachine(raw string) string {
	if m := strings.TrimSpace(raw); m != "" && m != node.LocalID {
		return m
	}
	if d.nodeID != "" {
		return d.nodeID
	}
	return node.LocalID
}

func New(parentCtx context.Context, dataDir string, authToken string, customSpawner CustomSpawner) (*Daemon, error) {
	ptyRoot := filepath.Join(dataDir, "pty")
	screensDir := filepath.Join(ptyRoot, "screens")
	dropsDir := filepath.Join(ptyRoot, "drops")
	for _, dir := range []string{ptyRoot, screensDir, dropsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	st, err := config.LoadStore(filepath.Join(ptyRoot, "sessions.json"), persistedStore{
		Sessions: make(map[string]persistedSession),
	})
	if err != nil {
		return nil, err
	}

	if customSpawner == nil {
		customSpawner = proc.StartPTY
	}

	ctx, cancel := context.WithCancel(parentCtx)
	d := &Daemon{
		rootCtx:    ctx,
		commands:   harness.NewCommandHost(),
		rootCancel: cancel,
		nodeID:     resolveDaemonNodeID(dataDir),
		dataDir:    ptyRoot,
		screensDir: screensDir,
		dropsDir:   dropsDir,
		authToken:  authToken,
		spawner:    customSpawner,
		store:      st,
		sessions:   make(map[string]*managedSession),
		subs:       make(map[string]*subscriber),
		seenCmdIDs: make(map[string]string),
	}

	d.restoreCorpsesOnBoot()
	go d.periodicScreenSaver()
	return d, nil
}

func (d *Daemon) Close() {
	d.rootCancel()
	d.commands.Close()

	d.mu.RLock()
	list := make([]*managedSession, 0, len(d.sessions))
	for _, ms := range d.sessions {
		list = append(list, ms)
	}
	d.mu.RUnlock()

	for _, ms := range list {
		ms.mu.Lock()
		p := ms.pty
		// Detach `ms.pty` before closing so intentional daemon shutdown preserves `RUNNING` status in `sessions.json`,
		// allowing next boot to restore them as `LOST` corpses (`D-10`)!
		ms.pty = nil
		ms.mu.Unlock()
		if p != nil {
			_ = p.Close()
		}
	}

	d.pumpWg.Wait()
	d.flushDirtyScreens()
	d.saveSessionsSnapshot()
}

func (d *Daemon) recordCommandIDLocked(cmdID, sessionID string) {
	if cmdID == "" {
		return
	}
	if _, exists := d.seenCmdIDs[cmdID]; !exists {
		d.seenCmdOrder = append(d.seenCmdOrder, cmdID)
	}
	d.seenCmdIDs[cmdID] = sessionID
	for len(d.seenCmdOrder) > maxSeenCommandIDs {
		oldest := d.seenCmdOrder[0]
		d.seenCmdOrder[0] = ""
		d.seenCmdOrder = d.seenCmdOrder[1:]
		delete(d.seenCmdIDs, oldest)
	}
}

func (d *Daemon) deleteSessionCommandIDsLocked(sessionID string) {
	if len(d.seenCmdIDs) == 0 {
		return
	}
	for cmdID, sid := range d.seenCmdIDs {
		if sid == sessionID {
			delete(d.seenCmdIDs, cmdID)
		}
	}
	kept := d.seenCmdOrder[:0]
	for _, cmdID := range d.seenCmdOrder {
		if _, ok := d.seenCmdIDs[cmdID]; ok {
			kept = append(kept, cmdID)
		}
	}
	for i := len(kept); i < len(d.seenCmdOrder); i++ {
		d.seenCmdOrder[i] = ""
	}
	d.seenCmdOrder = kept
}

func (d *Daemon) spawnIntoSession(ms *managedSession, initialCommand string, prefillCommand string, launchEnv []string) error {
	ms.mu.Lock()
	shellID := ms.meta.ShellID
	prog := ms.meta.Shell
	rawCwd := ms.meta.Cwd
	cols := ms.cols
	rows := ms.rows
	ms.prefilled = prefillCommand == ""
	ms.mu.Unlock()

	cwd, cwdErr := resolveAndValidateCwd(rawCwd)
	if cwdErr != nil {
		return cwdErr
	}

	exe, args, baseLabel := shellLaunchSpec(shellID, prog, initialCommand)
	env := proc.MergeLaunchEnv(append(proc.UserEnviron(), "TERM=xterm-256color", "COLORTERM=truecolor"), launchEnv)
	pt, err := d.spawner(d.rootCtx, proc.PTYSpec{
		Path: exe,
		Args: args,
		Dir:  cwd,
		Env:  env,
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		return err
	}

	ms.mu.Lock()
	ms.pty = pt
	ms.meta.AutoName = baseLabel
	ms.meta.Cwd = cwd
	ms.meta.Status = int32(ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_RUNNING)
	ms.meta.HasExitCode = false
	ms.meta.ExitCode = 0
	ms.mu.Unlock()

	// Pump PTY stdout into the fixed 512 KiB circular RingScreen (`0 B` heap growth!)
	d.pumpWg.Add(1)
	go func() {
		defer d.pumpWg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, rErr := pt.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				_, _ = ms.ring.Write(chunk)
				ms.dirtyScreen.Store(true)

				var metaChanged bool
				ms.mu.Lock()
				shouldPrefill := !ms.prefilled
				ms.prefilled = true
				ms.vt.Feed(chunk, func(title, nextCwd string) {
					if title != "" && title != ms.meta.AutoName {
						ms.meta.AutoName = title
						metaChanged = true
					}
					if nextCwd != "" && nextCwd != ms.meta.Cwd {
						ms.meta.Cwd = nextCwd
						metaChanged = true
					}
				})
				ms.mu.Unlock()

				d.wakeAllOutputSubscribers()

				if shouldPrefill && prefillCommand != "" {
					// Prefill `firstCommand` onto the newly rendered prompt line WITHOUT pressing Enter (`D-10`)!
					go func(cmdText string) {
						time.Sleep(80 * time.Millisecond)
						_, _ = pt.Write([]byte(cmdText))
					}(prefillCommand)
				}
				if metaChanged {
					d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
						Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
						Session: ms.toProto(),
					})
				}
			}
			if rErr != nil {
				break
			}
		}

		exitCode := pt.ExitCode()
		var exitedNormally bool
		ms.mu.Lock()
		// Only transition status if `pt` is still the active generation (not detached by `Daemon.Close` or `Restart`)!
		if ms.pty == pt {
			ms.pty = nil
			exitedNormally = true
			st := ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_EXITED
			if exitCode != 0 {
				st = ptyv1.TerminalRunStatus_TERMINAL_RUN_STATUS_FAILED
			}
			ms.meta.Status = int32(st)
			ms.meta.ExitCode = exitCode
			ms.meta.HasExitCode = true
			ms.meta.AutoName = baseLabel
		}
		ms.mu.Unlock()

		if exitedNormally && d.rootCtx.Err() == nil {
			d.flushDirtyScreens()
			d.saveSessionsSnapshot()
			d.broadcastMeta(&ptyv1.StreamTerminalEventsResponse{
				Kind:    ptyv1.TerminalEventKind_TERMINAL_EVENT_KIND_SESSION_UPSERT,
				Session: ms.toProto(),
			})
		}
	}()

	return nil
}
