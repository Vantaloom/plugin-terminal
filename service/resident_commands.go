package service

import (
	"context"
	"errors"
	"log"
	"time"

	"vantaloom.dev/sdk/go/harness"
)

type commandSupervisor interface {
	Start(context.Context, harness.ExecSpec) (harness.ExecSnapshot, error)
	ReadOutput(context.Context, string, uint64, time.Duration, int) (harness.ExecSnapshot, error)
	WriteInputContext(context.Context, string, string, bool) error
	KillContext(context.Context, string) error
	WaitForExit(context.Context, string) (int, error)
	Detach(string)
}

func (c *CapabilityHandler) listCommands(ctx context.Context, conv string) ([]harness.ExecSnapshot, error) {
	if c.resident != nil {
		return c.resident.List(ctx, conv)
	}
	return c.local.ListConversation(conv), nil
}

func (c *CapabilityHandler) runningCommands(ctx context.Context) ([]harness.RunningProcess, int, error) {
	if c.resident != nil {
		return c.resident.Running(ctx)
	}
	running, failed := c.local.RunningProcesses()
	return running, failed, nil
}

// ConnectCommands runs before serving any calls. Keep the old lease behaviour
// when upgrading from a daemon that only hosts interactive terminals.
func (c *CapabilityHandler) ConnectCommands(ctx context.Context, g *Gateway) error {
	disc, err := g.ensureDaemon(ctx)
	if err != nil {
		return err
	}
	if !disc.Commands {
		return nil
	}
	c.resident = &harness.CommandClient{HTTP: g.rpcCli, Endpoint: func(ctx context.Context) (string, string, error) {
		d, err := g.ensureDaemon(ctx)
		if err != nil {
			return "", "", err
		}
		return d.Addr, d.Token, nil
	}}
	c.procSup = c.resident
	if c.book != nil {
		cur, _ := c.book.store.Get()
		var cut []backgroundEntry
		for _, entry := range cur.Cut {
			snap, err := c.procSup.ReadOutput(harness.WithConversationID(ctx, entry.ConversationID), entry.ShellID, 0, 0, 1)
			if err != nil && !errors.Is(err, harness.ErrUnknownShell) && !errors.Is(err, harness.ErrShellConversationMismatch) {
				return err
			}
			if err != nil || snap.StartedAtMs != entry.StartedAtMs {
				cut = append(cut, entry)
				continue
			}
			c.waker.noteCallerNode(entry.ShellID, entry.CallerNode)
			if snap.Running {
				c.book.add(entry)
			}
		}
		c.book.update(func(state backgroundLedger) backgroundLedger { state.Cut = cut; return state })
	}
	go c.watchCommands(ctx)
	return nil
}

func (c *CapabilityHandler) watchCommands(ctx context.Context) {
	for ctx.Err() == nil {
		ev, err := c.resident.NextEvent(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[terminal] command events: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
				continue
			}
		}
		if ev == nil {
			continue
		}
		if ev.Kind == "exited" {
			c.book.remove(ev.Snapshot.ShellID)
		}
		if c.waker != nil {
			go c.waker.handle(*ev)
		}
	}
}
