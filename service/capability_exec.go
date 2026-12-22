package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
)

func (c *CapabilityHandler) InvokeCapabilityTool(
	ctx context.Context,
	req *connect.Request[harnessv1.InvokeCapabilityToolRequest],
) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
	msg := req.Msg
	ctx = harness.WithConversationID(ctx, msg.GetConversationId())
	rawArgs := []byte(msg.GetArgumentsJson())
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		rawArgs = []byte(`{}`)
	}

	errResp := func(err error) (*connect.Response[harnessv1.InvokeCapabilityToolResponse], error) {
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: err.Error(),
			IsError:     true,
		}), nil
	}
	if isTerminalTool(msg.GetToolName()) {
		return c.invokeTerminalTool(ctx, msg, rawArgs)
	}

	toolName := msg.GetToolName()
	switch toolName {
	case "vantaloom_remote_exec",
		"vantaloom_remote_process_output",
		"vantaloom_remote_process_input",
		"vantaloom_remote_process_kill":
		if err := requireRemoteExecMachineArg(msg, rawArgs, toolName); err != nil {
			return errResp(err)
		}
	}

	switch toolName {
	case "vantaloom_exec", "vantaloom_remote_exec":
		if msg.GetReadOnlyMount() {
			return errResp(errors.New("terminal: target workspace mount is read-only"))
		}
		var p struct {
			Command    string `json:"command"`
			Cmd        string `json:"cmd"`
			Purpose    string `json:"purpose"`
			NotifyMs   int    `json:"notify_after_ms"`
			Cwd        string `json:"cwd"`
			Workdir    string `json:"workdir"`
			ShellID    string `json:"shell_id"`
			Background *bool  `json:"background"`
			IsDaemon   *bool  `json:"is_daemon"`
			TimeoutMs  int    `json:"timeout_ms"`
			WaitMs     int    `json:"wait_ms"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return errResp(err)
		}
		cmdStr := strings.TrimSpace(p.Command)
		if cmdStr == "" {
			cmdStr = strings.TrimSpace(p.Cmd)
		}
		if cmdStr == "" {
			return errResp(errors.New("command is required"))
		}

		isBackground := false
		if p.Background != nil {
			isBackground = *p.Background
		} else if p.IsDaemon != nil {
			isBackground = *p.IsDaemon
		} else if p.WaitMs > 0 && p.WaitMs <= 2000 {
			isBackground = true
		}

		autoBackground := false
		if !isBackground {
			if blocked, _ := harness.CheckCommandWait(cmdStr); blocked {
				isBackground, autoBackground = true, true
			}
		}

		var waitDur time.Duration
		if isBackground {
			if p.WaitMs > 0 {
				waitDur = time.Duration(min(max(100, p.WaitMs), 10000)) * time.Millisecond
			} else {
				waitDur = 1200 * time.Millisecond
			}
		} else {
			if p.TimeoutMs > 0 {
				waitDur = time.Duration(min(max(1000, p.TimeoutMs), 300000)) * time.Millisecond
			} else if p.WaitMs > 2000 {
				waitDur = time.Duration(min(p.WaitMs, 300000)) * time.Millisecond
			} else {
				waitDur = 60 * time.Second
			}
		}

		rawCwd := strings.TrimSpace(p.Cwd)
		if rawCwd == "" {
			rawCwd = strings.TrimSpace(p.Workdir)
		}
		cwd, err := resolveCommandCwd(msg, rawCwd)
		if err != nil {
			return errResp(err)
		}
		roots := workspaceRootsOf(msg)

		_, extraEnv, err := c.preferences.launch(ctx)
		if err != nil {
			return errResp(err)
		}
		localEnv := msg.GetLocalProcessEnv()
		vtlURL := strings.TrimSpace(localEnv["VTL_SESSION_URL"])
		vtlTok := strings.TrimSpace(localEnv["VTL_SESSION_TOKEN"])
		if vtlURL != "" && vtlTok != "" {
			extraEnv = append(extraEnv,
				"VTL_SESSION_URL="+vtlURL,
				"VTL_SESSION_TOKEN="+vtlTok,
			)
		}
		prependDir := strings.TrimSpace(localEnv["VTL_BIN_DIR"])

		snapshotID := c.history.begin(msg, c.env.EffectiveNodeID(), cmdStr, cwd, roots, isBackground)
		releaseLease := c.acquireLease("exec:" + msg.GetConversationId())
		snap, err := c.procSup.Start(ctx, harness.ExecSpec{
			ConversationID: msg.GetConversationId(),
			ShellID:        p.ShellID,
			Command:        cmdStr,
			Purpose:        harness.ClampCommandPurpose(p.Purpose),
			Background:     isBackground,
			NotifyAfter:    time.Duration(min(max(0, p.NotifyMs), 24*3600*1000)) * time.Millisecond,
			Cwd:            cwd,
			WaitDuration:   waitDur,
			ExtraEnv:       extraEnv,
			PrependPathDir: prependDir,
		})
		if snap.ShellID != "" && c.waker != nil && strings.TrimSpace(msg.GetCallerNodeId()) != "" {
			c.waker.noteCallerNode(snap.ShellID, msg.GetCallerNodeId())
		}
		var changes []*harnessv1.CapabilityToolFileChange
		if err != nil || !snap.Running {
			releaseLease()
			if snap.ShellID == "" || snap.Running {
				c.history.cancel(snapshotID)
			} else {
				changes = c.history.finish(snapshotID, msg.GetToolName())
			}
		} else {
			if c.resident != nil {
				// The daemon owns this process now. Only the foreground RPC blocks handoff.
				keepAwake := c.acquireLease("resident-command:" + snap.ShellID)
				releaseLease()
				releaseLease = keepAwake
			}
			c.book.add(backgroundEntry{
				CallerNode:     msg.GetCallerNodeId(),
				ConversationID: msg.GetConversationId(), ShellID: snap.ShellID, Command: snap.Command,
				Purpose: snap.Purpose, StartedAtMs: snap.StartedAtMs,
			})
			go func(shellID string) {
				defer releaseLease()
				defer c.book.remove(shellID)
				for {
					s, rErr := c.procSup.ReadOutput(context.Background(), shellID, ^uint64(0), 5*time.Second, 1)
					if rErr != nil || !s.Running {
						c.history.finish(snapshotID, msg.GetToolName())
						return
					}
				}
			}(snap.ShellID)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				exitMinusOne := -1
				snap.Running = false
				if snap.ExitCode == nil {
					snap.ExitCode = &exitMinusOne
				}
				if strings.TrimSpace(snap.Output) != "" {
					snap.Output = strings.TrimRight(snap.Output, "\n") + "\n[terminated: command interrupted]"
				} else {
					snap.Output = "[terminated: command interrupted]"
				}
				rawSnap, _ := json.Marshal(snap)
				return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
					ContentText: string(rawSnap),
					IsError:     true,
				}), nil
			}
			return errResp(err)
		}
		if !isBackground && snap.Running {
			c.procSup.Detach(snap.ShellID)
			snap.Background = true
			note := fmt.Sprintf("[still running after %s: moved to the background as shell_id %s; follow it with vantaloom_process_output, stop it with vantaloom_process_kill]", waitDur.Truncate(time.Millisecond), snap.ShellID)
			if strings.TrimSpace(snap.Output) != "" {
				snap.Output = strings.TrimRight(snap.Output, "\n") + "\n" + note
			} else {
				snap.Output = note
			}
			rawSnap, _ := json.Marshal(snap)
			return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{ContentText: string(rawSnap)}), nil
		}
		if autoBackground && snap.Running {
			note := fmt.Sprintf("[this command mostly waits (long sleep / log follow / polling loop), so it was started in the background as shell_id %s; you will be told when it ends. Follow it with vantaloom_process_output, stop it with vantaloom_process_kill]", snap.ShellID)
			if strings.TrimSpace(snap.Output) != "" {
				snap.Output = strings.TrimRight(snap.Output, "\n") + "\n" + note
			} else {
				snap.Output = note
			}
		}
		if !isBackground && !snap.Running && snap.Killed {
			if strings.TrimSpace(snap.Output) != "" {
				snap.Output = strings.TrimRight(snap.Output, "\n") + "\n[terminated: command interrupted]"
			} else {
				snap.Output = "[terminated: command interrupted]"
			}
		}
		rawSnap, _ := json.Marshal(snap)
		isErr := !snap.Running && ((snap.Killed && !isBackground) || (snap.ExitCode != nil && *snap.ExitCode != 0))
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: string(rawSnap),
			IsError:     isErr,
			Changes:     changes,
		}), nil

	case "vantaloom_process_output", "vantaloom_remote_process_output":
		var p struct {
			ShellID    string `json:"shell_id"`
			FromOffset uint64 `json:"from_offset"`
			WaitMs     int    `json:"wait_ms"`
			Kill       bool   `json:"kill"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return errResp(err)
		}
		if p.Kill {
			return errResp(errors.New("vantaloom_process_output is read-only; call `vantaloom_process_kill` to terminate a background process"))
		}
		waitMs := min(max(0, p.WaitMs), 30000)
		waitDur := time.Duration(waitMs) * time.Millisecond
		snap, err := c.procSup.ReadOutput(ctx, p.ShellID, p.FromOffset, waitDur, 0)
		if err != nil {
			return errResp(err)
		}
		rawSnap, _ := json.Marshal(snap)
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: string(rawSnap),
		}), nil

	case "vantaloom_process_input", "vantaloom_remote_process_input":
		var p struct {
			ShellID    string `json:"shell_id"`
			Input      string `json:"input"`
			CloseStdin bool   `json:"close_stdin"`
			WaitMs     int    `json:"wait_ms"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return errResp(err)
		}
		before, err := c.procSup.ReadOutput(ctx, p.ShellID, ^uint64(0)>>1, 0, 1)
		if err != nil {
			return errResp(err)
		}
		if err := c.procSup.WriteInputContext(ctx, p.ShellID, p.Input, p.CloseStdin); err != nil {
			return errResp(err)
		}
		waitMs := 1000
		if p.WaitMs > 0 {
			waitMs = min(max(50, p.WaitMs), 10000)
		}
		snap, err := c.procSup.ReadOutput(ctx, p.ShellID, before.TotalBytes, time.Duration(waitMs)*time.Millisecond, 0)
		if err != nil {
			return errResp(err)
		}
		rawSnap, _ := json.Marshal(snap)
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: string(rawSnap),
		}), nil

	case "vantaloom_process_kill", "vantaloom_remote_process_kill":
		var p struct {
			ShellID string `json:"shell_id"`
		}
		if err := json.Unmarshal(rawArgs, &p); err != nil {
			return errResp(err)
		}
		shellID := strings.TrimSpace(p.ShellID)
		if shellID == "" {
			return errResp(errors.New("shell_id is required"))
		}
		if _, err := c.procSup.ReadOutput(ctx, shellID, 0, 0, 0); err != nil {
			return errResp(err)
		}
		if c.waker != nil {
			c.waker.noteAgentKill(shellID)
		}
		if err := c.procSup.KillContext(ctx, shellID); err != nil {
			return errResp(err)
		}
		snap, err := c.procSup.ReadOutput(ctx, shellID, 0, 50*time.Millisecond, 0)
		if err != nil {
			return errResp(err)
		}
		rawSnap, _ := json.Marshal(snap)
		return connect.NewResponse(&harnessv1.InvokeCapabilityToolResponse{
			ContentText: string(rawSnap),
		}), nil

	default:
		return errResp(fmt.Errorf("terminal: unknown tool %s", msg.GetToolName()))
	}
}
