// 终端会话系统插件（`core.terminal-sessions`）：连接独立常驻守护进程 `vantaloom-pty`，支持真 ConPTY、512KiB 环形缓冲、硬背压与 D-10 lost 遗体恢复。

import { createElement } from "react"
import { SETTINGS_DIALOG_IDS, SETTINGS_PAGE_GROUPS, settingsPagesList, type SettingsPageEntry } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { TerminalSettings } from "./terminal-settings"
import { SquareTerminalIcon } from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { TERMINAL_SESSIONS_SERVICE } from "./api"
import { MESSAGES, NS } from "./i18n"
import { TerminalSessionsServiceImpl } from "./service/terminal-sessions-service"

export const inject = ["ui", "shell", "workspaceFiles", "backend", "machines"]
export const provides = [TERMINAL_SESSIONS_SERVICE]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.terminal-sessions"))
  new TerminalSessionsServiceImpl(ctx)
  const page: SettingsPageEntry = {
    id: "terminal-sessions",
    settingsFor: ["builtin.terminal-station", "builtin.tab-terminal", "builtin.terminal-sessions"],
    group: "extensions", order: 65, mode: "scroll", scope: "machine",
    label: t(NS, "preferences"), icon: SquareTerminalIcon,
    render: () => createElement(TerminalSettings),
  }
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.extensions), page)
  ctx.ui.contribute<SettingsPageEntry>(settingsPagesList(SETTINGS_DIALOG_IDS.settings), {
    ...page, group: SETTINGS_PAGE_GROUPS.resources, requiresPin: true,
  })
}
