// The terminals of Vantaloom. The program has two roles: the plugin, which the kernel starts and stops, and the daemon the
// shells live in (`daemon <data directory>`), which the plugin starts and which stays when the plugin goes.
//
// The plugin also gives agents their commands (vantaloom_exec, vantaloom_process_*) and terminal tools, and lists what is
// running for the workbench and the task manager.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"vantaloom.dev/plugins/terminal/daemon"
	"vantaloom.dev/plugins/terminal/service"
	"vantaloom.dev/proto/gen/vantaloom/harness/v1/harnessv1connect"
	"vantaloom.dev/proto/gen/vantaloom/plugins/agent_processes/v1/agent_processesv1connect"
	"vantaloom.dev/proto/gen/vantaloom/resources/v1/resourcesv1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "daemon" {
		daemon.Run(os.Args[2])
		return
	}
	plugin.Run("builtin.terminal-sessions", func(env plugin.RuntimeEnv, scope *plugin.Scope, mux *http.ServeMux) error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		gw := service.NewGateway(env.DataDir, self)

		capSvc := service.NewCapabilityHandler(env)
		capSvc.UseTerminals(gw)
		capSvc.RegisterPreferences(mux, gw)
		if err := capSvc.ConnectCommands(scope.Context(), gw); err != nil {
			return err
		}
		scope.Effect("terminal.cap.close", capSvc.Close)
		// Background commands the restart stopped: tell their agents (restart_report.go). The kernel wakes this
		// plugin at boot (manifest `wakeOnBoot`) so the report does not wait for someone to open a terminal.
		scope.Go("terminal.report-cut-by-restart", func(ctx context.Context) {
			for attempt := 1; ctx.Err() == nil && attempt <= 20; attempt++ {
				err := capSvc.ReportProcessesCutByRestart(ctx)
				if err == nil {
					return
				}
				log.Printf("[terminal] report background commands cut by the restart (attempt %d): %v", attempt, err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(attempt) * time.Second):
				}
			}
		})
		capPath, capHandler := harnessv1connect.NewHarnessCapabilityServiceHandler(capSvc, transport.DefaultHandlerOptions()...)
		mux.Handle(capPath, capHandler)
		procPath, procHandler := agent_processesv1connect.NewAgentProcessServiceHandler(service.NewAgentProcessHandler(capSvc), transport.DefaultHandlerOptions()...)
		mux.Handle(procPath, procHandler)
		// Process ownership (L50 / L51): reached through the `resources.processes.terminal` capability.
		ownerPath, ownerHandler := resourcesv1connect.NewProcessOwnerServiceHandler(service.NewProcessOwner(capSvc, gw), transport.DefaultHandlerOptions()...)
		mux.Handle(ownerPath, ownerHandler)
		mux.Handle("/", gw)
		return nil
	})
}
