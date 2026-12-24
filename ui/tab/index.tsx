// 终端插件（builtin.tab-terminal）：右侧标签页里的两种标签——
//   · 终端：一个标签一个终端（数据来自终端会话服务 terminalSessions），可以开多个。关掉标签终端照旧开着（像 tmux：
//     终端住在终端核心里，左轨「终端」的清单里还看得见、点得开）；要结束它用「…」里的「关闭终端」；
//   · 命令：对话里命令卡片「在侧边打开」，一条命令一个标签，不进标签目录。
// 终端照旧版终端页搬（xterm、显示偏好、复制粘贴键、拖文件），终端清单在左轨「终端」，右边那一列按钮挪到了顶栏。

import "@xterm/xterm/css/xterm.css"
import "./terminal.css"

import { SquareTerminalIcon, TerminalIcon } from "lucide-react"
import type { Context, TabRenderProps } from "@vantaloom/workbench-kernel"

import { CONVERSATION_EVENTS } from "@vantaloom/plugin-sdk/plugins/conversation/extension-points"
import { DROP_TARGETS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { KEYBINDINGS, type KeybindingEntry } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"

import { terminalName } from "../sessions/api"

import { commandTabTitle, CommandTabView } from "./command-tab"
import { applyTerminalTabSync, planTerminalTabSync, type TerminalMembership } from "./conversation-tab-sync"
import { terminalSplitDropTarget } from "./split-drop-target"
import { consumeTabDetaching, letGoOfTerminal } from "./tab-session-owners"
import {
  releaseTabSessions,
  resetTerminalTabOwners,
  tabSessionIdsOf,
  TerminalLauncherRowMenu,
  TerminalTabView,
} from "./terminal-tab"
import { MESSAGES, NS } from "./i18n"

export const inject = ["ui", "tabs", "terminalSessions"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES))
  ctx.effect(() => () => resetTerminalTabOwners(), "tab-terminal.owners")
  ctx.ui.contribute(DROP_TARGETS, terminalSplitDropTarget(ctx))
  ctx.ui.contribute<KeybindingEntry>(KEYBINDINGS, {
    id: "terminal.open",
    order: 70,
    label: () => t(NS, "key.open"),
    keys: "Ctrl/⌘+`",
    when: () => Boolean(ctx.tabs.getFocusedGroup()),
    run: () => {
      const group = ctx.tabs.getFocusedGroup()
      if (!group) return
      ctx.tabs.setPaneOpen(true)
      ctx.tabs.open(group, "terminal")
    },
  })

  // 浏览器闲时预加载 xterm 渲染面分块，点击「终端」时 0ms 直接挂载不卡包下载
  ctx.effect(() => {
    if (typeof window === "undefined") return () => {}
    const timer = window.setTimeout(() => {
      void import("../terminal-tab-group").catch(() => {})
    }, 350)
    return () => window.clearTimeout(timer)
  }, "tab-terminal.preload-xterm")

  ctx.tabs.registerKind({
    id: "terminal",
    persistParams: ["sessionId", "splitTree"],
    resourceIds: tabSessionIdsOf,
    title: () => t(NS, "title"),
    icon: <SquareTerminalIcon />,
    order: 10,
    singleton: false,
    // 换版本后由下面的归属同步按还开着的终端重新开。
    reopensItself: true,
    keywords: t(NS, "keywords"),
    wrapLauncherRow: ({ groupId, open, row }) => (
      <TerminalLauncherRowMenu groupId={groupId} openTab={open} row={row} />
    ),
    render: (props: TabRenderProps) => <TerminalTabView {...props} />,
    // 点标签页「×」/ 中键 / Alt+W 关闭终端标签：终端只属于这个会话时一起结束（不在终端页残留孤儿终端）；还属于别的会话时
    // 只让它离开这个会话（L62）。归属同步关掉的标签（终端离开了这个会话）不动终端。
    onClose: (tab, groupId) => {
      const ids = releaseTabSessions(tab, groupId)
      if (consumeTabDetaching(tab.id)) return
      for (const id of ids) letGoOfTerminal(id, groupId, ctx.terminalSessions)
    },
  })
  // 终端的所属会话 → 那些会话的标签页（conversation-tab-sync.ts）。同一次调用里先建终端、再开标签的（新建菜单、Ctrl+`）
  // 已经自己开了标签：放到微任务里对账，看到已有标签就不再开。
  let membership: TerminalMembership = new Map()
  let syncQueued = false
  const syncTabs = () => {
    syncQueued = false
    const sessions = ctx.terminalSessions.list()
    const next: TerminalMembership = new Map(sessions.map((session) => [session.id, session.conversationIds]))
    const plan = planTerminalTabSync(membership, next)
    membership = next
    if (plan.show.length === 0 && plan.hide.length === 0) return
    applyTerminalTabSync(plan, ctx.tabs, (id) => {
      const session = ctx.terminalSessions.get(id)
      return session ? terminalName(session) : undefined
    })
  }
  ctx.effect(
    () =>
      ctx.terminalSessions.subscribe(() => {
        if (syncQueued) return
        syncQueued = true
        queueMicrotask(syncTabs)
      }),
    "tab-terminal.membership-tabs"
  )
  // 终端被结束了（标签里「关闭终端」、左轨「终端」里关的都一样）：指着它的单终端标签跟着关；分屏标签由内部自动剪枝，全灭时也跟着关。
  let known = new Map<string, readonly string[]>()
  ctx.effect(
    () =>
      ctx.terminalSessions.subscribe(() => {
        const next = new Map(ctx.terminalSessions.list().map((session) => [session.id, session.conversationIds]))
        const groupsToCheck = new Set<string>()
        for (const [id, groupIds] of known) {
          if (!next.has(id)) for (const groupId of groupIds) groupsToCheck.add(groupId)
        }
        if (ctx.tabs.getFocusedGroup()) groupsToCheck.add(ctx.tabs.getFocusedGroup()!)
        for (const groupId of groupsToCheck) {
          for (const tab of ctx.tabs.getGroup(groupId).tabs) {
            if (tab.kind !== "terminal") continue
            const ids = tabSessionIdsOf(tab)
            if (ids.length > 0 && ids.every((sid) => !next.has(sid))) {
              ctx.tabs.close(groupId, tab.id)
            }
          }
        }
        known = next
      }),
    "tab-terminal.follow-close"
  )
  ctx.tabs.registerKind({
    id: "command",
    persistParams: [],
    title: () => t(NS, "command.label"),
    icon: <TerminalIcon />,
    order: 11,
    launcher: false,
    singleton: false,
    titleOf: (tab) => commandTabTitle(tab.params),
    render: (props: TabRenderProps) => <CommandTabView {...props} />,
  })
  ctx.on(CONVERSATION_EVENTS.openCommand, ({ groupId, event }) => {
    const meta = event.shellMeta
    const command = (meta?.command ?? event.title ?? "").trim()
    ctx.tabs.setPaneOpen(true)
    ctx.tabs.open(groupId, "command", {
      key: event.id,
      params: { command, output: event.detail ?? "", cwd: meta?.cwd, exitCode: meta?.exitCode, status: meta?.status },
    })
  })
}
