// 命令标签：对话里命令卡片「在侧边打开」——一条命令连同它的输出。命令着色、可换行；输出等宽、保留空白，
// 占满剩下的高度自己滚。（原在 plugins/tabs/tab-views.tsx，随终端一起搬到这个插件。）

import * as React from "react"
import { CheckIcon, CopyIcon, FolderIcon } from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import type { TabRenderProps } from "@vantaloom/workbench-kernel"

import { useConversation } from "@vantaloom/plugin-sdk/plugins/conversation-data/api"
import { ShellCommandText } from "@vantaloom/plugin-sdk/plugins/conversation-flow/api"
import { TabHeader, TabHeaderButton, TabHeaderLead, TabHeaderSpacer } from "@vantaloom/plugin-sdk/shared/tab-header"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

export function commandTabTitle(params?: Readonly<Record<string, unknown>>): string {
  const command = typeof params?.command === "string" ? params.command.trim() : ""
  const first = command.split(/\s+/)[0] ?? ""
  return first ? t(NS, "command.withFirst", { first }) : t(NS, "command.label")
}

export function CommandTabView({ tab, groupId }: TabRenderProps) {
  const _t = useT(NS)
  const { events } = useConversation(groupId)
  const event = tab.params?.command === undefined ? events.find(item => item.id === tab.key) : undefined
  const params = event ? {
    command: event.shellMeta?.command ?? event.title, output: event.detail,
    cwd: event.shellMeta?.cwd, exitCode: event.shellMeta?.exitCode,
  } : tab.params ?? {}
  const command = typeof params.command === "string" ? params.command : ""
  const output = typeof params.output === "string" ? params.output : ""
  const cwd = typeof params.cwd === "string" ? params.cwd : ""
  const exitCode = typeof params.exitCode === "number" ? params.exitCode : undefined
  const [copied, setCopied] = React.useState(false)
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <TabHeader>
            <TabHeaderLead title={commandTabTitle(params)} subtitle={cwd || undefined} />
            {exitCode !== undefined && exitCode !== 0 ? (
              <span className="shrink-0 pl-1 text-destructive">{_t("exitCode.label")} {exitCode}</span>
            ) : null}
            <TabHeaderSpacer />
            <TabHeaderButton
              label={copied ? _t("copy.copied") : _t("copy.command")}
              disabled={!command}
              onClick={() =>
                void copyTextToClipboard(command).then((ok) => {
                  if (!ok) return
                  setCopied(true)
                  window.setTimeout(() => setCopied(false), 1500)
                })
              }
            >
              {copied ? <CheckIcon /> : <CopyIcon />}
            </TabHeaderButton>
          </TabHeader>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "terminal.command", id: tab.id, scope: groupId }} className="min-w-44">
          <ContextMenuItem
            disabled={!command}
            onSelect={() =>
              void copyTextToClipboard(command).then((ok) => {
                if (ok) toast(_t("copy.copiedCommand"))
                else toast.error(_t("copy.failed"))
              })
            }
          >
            <CopyIcon />
            {_t("copy.command")}</ContextMenuItem>
          {cwd ? (
            <ContextMenuItem
              onSelect={() =>
                void copyTextToClipboard(cwd).then((ok) => {
                  if (ok) toast(_t("copy.copiedCwd"))
                  else toast.error(_t("copy.failed"))
                })
              }
            >
              <FolderIcon />
              {_t("copy.cwd")}</ContextMenuItem>
          ) : null}
        </ContextMenuContent>
      </ContextMenu>
      <div className="shrink-0 border-b border-border px-4 py-3">
        <div className="mb-1 text-label text-muted-foreground">{_t("command.label")}</div>
        <pre className="vtl-cmd-command max-h-none! select-text">
          <ShellCommandText command={command} />
        </pre>
      </div>
      <div className="flex min-h-0 flex-1 flex-col px-4 py-3">
        <div className="mb-1 text-label text-muted-foreground">{_t("output.label")}</div>
        <pre className="min-h-0 flex-1 overflow-auto font-mono text-label leading-4 whitespace-pre text-foreground select-text">
          {output || _t("output.none")}
        </pre>
      </div>
    </div>
  )
}
