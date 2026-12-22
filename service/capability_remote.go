package service

import (
	"encoding/json"
	"errors"
	"strings"

	harnessv1 "vantaloom.dev/proto/gen/vantaloom/harness/v1"
	"vantaloom.dev/sdk/go/harness"
)

const schemaMachineReq = `"machine":{"type":"string","description":"Authorized remote machine ID to execute on"}`

func remoteExecToolDescriptors(owner string) []*harnessv1.CapabilityToolDescriptor {
	ro := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_READ_ONLY
	ex := harnessv1.CapabilityRiskLevel_CAPABILITY_RISK_LEVEL_SYSTEM_EXEC
	return []*harnessv1.CapabilityToolDescriptor{
		{
			Name:               "vantaloom_remote_exec",
			Title:              "Execute Command on Authorized Remote Machine",
			Description:        "Run a foreground or background command on an authorized remote machine (`machine`) inside a supervised OS process group. Leave `background: false` (default) for foreground commands (waits up to `timeout_ms`; still-running commands detach to background with `shellId`); set `background: true` for long-running servers/daemons. Use your native shell tool for local commands. " + harness.CommandShellHint(),
			InputSchemaJson:    `{"type":"object","properties":{` + schemaMachineReq + `,"command":{"type":"string"},"purpose":{"type":"string","description":"Short purpose in user's language (<= 20 chars)"},"cwd":{"type":"string","description":"Working directory on the remote machine"},"background":{"type":"boolean"},"timeout_ms":{"type":"integer"},"wait_ms":{"type":"integer"},"notify_after_ms":{"type":"integer"}},"required":["machine","command"]}`,
			RiskLevel:          ex,
			OwnerPluginId:      owner,
			CrossAgent:         true,
			AlwaysLoad:         true,
			RemoteMachinesOnly: true,
		},
		{
			Name:               "vantaloom_remote_process_output",
			Title:              "Read Remote Background Process Output",
			Description:        "Read incremental output from a remote background `shell_id` (`<machine>::<shell_id>` or with `machine`) starting at `from_offset`.",
			InputSchemaJson:    `{"type":"object","properties":{"shell_id":{"type":"string","description":"Remote shell_id (<machine>::<shell_id> or bare shell_id with machine)"},` + schemaMachineOpt + `,"from_offset":{"type":"integer"},"wait_ms":{"type":"integer","description":"Optional reactive wait duration in ms (0-30000)"}},"required":["shell_id"]}`,
			RiskLevel:          ro,
			ReadOnly:           true,
			ParallelSafe:       true,
			OwnerPluginId:      owner,
			CrossAgent:         true,
			AlwaysLoad:         true,
			RemoteMachinesOnly: true,
		},
		{
			Name:               "vantaloom_remote_process_input",
			Title:              "Send Stdin to Remote Background Process",
			Description:        "Write standard input to a running remote background `shell_id` (`<machine>::<shell_id>` or with `machine`).",
			InputSchemaJson:    `{"type":"object","properties":{"shell_id":{"type":"string"},` + schemaMachineOpt + `,"input":{"type":"string"},"close_stdin":{"type":"boolean"},"wait_ms":{"type":"integer"}},"required":["shell_id"]}`,
			RiskLevel:          ex,
			OwnerPluginId:      owner,
			CrossAgent:         true,
			AlwaysLoad:         true,
			RemoteMachinesOnly: true,
		},
		{
			Name:               "vantaloom_remote_process_kill",
			Title:              "Terminate Remote Background Process",
			Description:        "Terminate a running remote background `shell_id` (`<machine>::<shell_id>` or with `machine`) and its descendant process tree.",
			InputSchemaJson:    `{"type":"object","properties":{"shell_id":{"type":"string"},` + schemaMachineOpt + `},"required":["shell_id"]}`,
			RiskLevel:          ex,
			OwnerPluginId:      owner,
			CrossAgent:         true,
			AlwaysLoad:         true,
			RemoteMachinesOnly: true,
		},
	}
}

func requireRemoteExecMachineArg(msg *harnessv1.InvokeCapabilityToolRequest, rawArgs []byte, toolName string) error {
	if strings.TrimSpace(msg.GetCallerNodeId()) != "" {
		return nil
	}
	var p struct {
		Machine string `json:"machine"`
		ShellID string `json:"shell_id"`
	}
	_ = json.Unmarshal(rawArgs, &p)
	if sid := strings.TrimSpace(p.ShellID); strings.Contains(sid, "::") {
		prefix := strings.TrimSpace(sid[:strings.Index(sid, "::")])
		if prefix != "" && !strings.EqualFold(prefix, "local") {
			return nil
		}
	}
	m := strings.TrimSpace(p.Machine)
	if m == "" || strings.EqualFold(m, "local") {
		return errors.New(toolName + " requires an authorized remote machine ID (`machine`); use your native shell tool for local commands")
	}
	return nil
}
