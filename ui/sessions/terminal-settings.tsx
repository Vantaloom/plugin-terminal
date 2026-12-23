import * as React from "react"
import { create } from "@bufbuild/protobuf"
import {
  GetTerminalPreferencesRequestSchema, SaveTerminalPreferencesRequestSchema,
  TerminalPreferencesService, TerminalEnvVariableSchema, QosTier, type TerminalPreferences,
} from "@vantaloom/contracts"
import { useWorkbench } from "@vantaloom/workbench-kernel"
import { Button } from "@vantaloom/ui/components/button"
import { Input } from "@vantaloom/ui/components/input"
import { OptionSelect } from "@vantaloom/ui/components/option-select"
import { SettingsCard, SettingsRow, SettingsRowLabel } from "@vantaloom/ui/components/settings-card"
import { NetworkProxySelect } from "@vantaloom/plugin-sdk/plugins/network-proxy/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { useMachineShells } from "./api"
import { NS } from "./i18n"
import { makeCmdMeta, nodeHeaders } from "./service/terminal-stream-buffer"

export function TerminalSettings() {
  const ctx = useWorkbench()
  const id = ctx.backend?.nodeId || "local"
  return <SettingsBody key={id} nodeId={id} />
}

function SettingsBody({ nodeId }: { nodeId: string }) {
  const ctx = useWorkbench()
  const _t = useT(NS)
  const { shells } = useMachineShells({ id: nodeId })
  const [settings, set] = React.useState<TerminalPreferences>()
  const [busy, setBusy] = React.useState(false)
  const [status, setStatus] = React.useState("")
  const [error, setError] = React.useState("")
  const client = React.useMemo(() => ctx.backend.transport.client(TerminalPreferencesService), [ctx.backend])
  React.useEffect(() => {
    const ctl = new AbortController()
    void client.getTerminalPreferences(
      create(GetTerminalPreferencesRequestSchema, { target: { nodeId } }),
      { headers: nodeHeaders(nodeId), signal: ctl.signal }
    ).then((res) => { if (!ctl.signal.aborted) set(res.settings) })
      .catch((e: unknown) => { if (!ctl.signal.aborted) setError(String(e)) })
    return () => ctl.abort()
  }, [client, nodeId])
  if (!settings) return <p role="status">{error || _t("loading")}</p>
  const s = settings
  const patch = (change: Partial<TerminalPreferences>) => {
    setStatus("")
    setError("")
    set({ ...s, ...change })
  }
  const save = async () => {
    setBusy(true)
    setError("")
    try {
      const res = await client.saveTerminalPreferences(
        create(SaveTerminalPreferencesRequestSchema, { settings: s, meta: makeCmdMeta(QosTier.P1_CONTROL, nodeId) }),
        { headers: nodeHeaders(nodeId) }
      )
      set(res.settings)
      setStatus(_t("saved"))
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const proxied = s.proxyId !== "inherit"
  return (
    <SettingsCard
      title={_t("preferences")}
      action={
        <>
          {error ? <span role="alert" className="text-label text-destructive">{error}</span>
            : <span role="status" className="text-label text-muted-foreground">{status}</span>}
          <Button type="button" size="sm" disabled={busy} onClick={() => void save()}>{_t("save")}</Button>
        </>
      }
    >
      <SettingsRow>
        <SettingsRowLabel>{_t("shell.default")}</SettingsRowLabel>
        <OptionSelect size="sm" aria-label={_t("shell.default")} value={s.shellId || "__auto__"} disabled={busy}
          onValueChange={(v) => patch({ shellId: v === "__auto__" ? "" : v })}
          options={[{ value: "__auto__", label: _t("shell.default") },
            ...shells.map((sh) => ({ value: sh.id, label: sh.label })),
            ...(s.shellId && !shells.some((sh) => sh.id === s.shellId) ? [{ value: s.shellId, label: s.shellId, disabled: true }] : [])]} />
      </SettingsRow>
      <SettingsRow>
        <SettingsRowLabel>{_t("proxy")}</SettingsRowLabel>
        <div className="flex items-center gap-2">
          <OptionSelect size="sm" aria-label={_t("proxy")} value={proxied ? "custom" : "inherit"} disabled={busy}
            options={[{ value: "inherit", label: _t("inherit") }, { value: "custom", label: _t("custom") }]}
            onValueChange={(v) => patch({ proxyId: v === "inherit" ? "inherit" : "default" })} />
          {proxied && <NetworkProxySelect machine={nodeId} value={s.proxyId} disabled={busy} onChange={(proxyId) => patch({ proxyId })} />}
        </div>
      </SettingsRow>
      {proxied && s.proxyId !== "direct" && (
        <SettingsRow>
          <SettingsRowLabel>{_t("noProxy")}</SettingsRowLabel>
          <Input aria-label={_t("noProxy")} className="w-80" value={s.noProxy} disabled={busy} placeholder="localhost,127.0.0.1" onChange={(e) => patch({ noProxy: e.target.value })} />
        </SettingsRow>
      )}
      <SettingsRow>
        <SettingsRowLabel>{_t("environment")}</SettingsRowLabel>
        <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => patch({
          variables: [...s.variables, create(TerminalEnvVariableSchema, { name: "", value: "" })],
        })}>{_t("add")}</Button>
      </SettingsRow>
      {s.variables.map((v, i) => (
        <SettingsRow className="gap-2" key={i}>
          <Input aria-label={_t("variable")} placeholder={_t("variable")} value={v.name} disabled={busy} readOnly={v.value === undefined}
            onChange={(e) => patch({ variables: s.variables.map((a, j) => i === j ? { ...a, name: e.target.value } : a) })} />
          <Input aria-label={_t("value")} type="password" autoComplete="new-password" value={v.value ?? ""} disabled={busy}
            placeholder={v.value === undefined ? _t("savedValue") : _t("value")}
            onChange={(e) => patch({ variables: s.variables.map((a, j) => i === j ? { ...a, value: e.target.value } : a) })} />
          <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => patch({ variables: s.variables.filter((_, j) => i !== j) })}>{_t("remove")}</Button>
        </SettingsRow>
      ))}
    </SettingsCard>
  )
}
