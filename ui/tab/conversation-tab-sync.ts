import type { TabInstance } from "@vantaloom/workbench-kernel"

import { removeSessionsFromTree } from "../split-tree"

import { creating, markTabDetaching, splitTreeOf, tabSessionIdsOf, unbindTabOwner } from "./tab-session-owners"

// 会话侧边栏的终端标签跟着终端的所属会话走（L62）：归属是唯一的真相（终端核心里存着），这里只把它照到标签页上——
//   · 终端加进了某个会话 → 那个会话的标签页里出现它（不抢焦点，放在最后）；
//   · 终端离开了某个会话（拖出「智能体终端」文件夹、删会话时移出、在别处改了归属）→ 那个会话的标签页里它消失，终端照常开着。
// 终端没了的标签由「终端被结束了」那一段跟着关，不在这里。

/** 终端 id → 它的所属会话。 */
export type TerminalMembership = ReadonlyMap<string, readonly string[]>

export interface TerminalTabPair {
  groupId: string
  sessionId: string
}

export interface TerminalTabSyncPlan {
  show: TerminalTabPair[]
  hide: TerminalTabPair[]
}

/** 两次归属之间要在标签页上做的事；终端没了的不算（hide 只给还活着的终端）。 */
export function planTerminalTabSync(prev: TerminalMembership, next: TerminalMembership): TerminalTabSyncPlan {
  const show: TerminalTabPair[] = []
  const hide: TerminalTabPair[] = []
  for (const [sessionId, groups] of next) {
    const before = prev.get(sessionId) ?? []
    for (const groupId of groups) {
      if (!before.includes(groupId)) show.push({ groupId, sessionId })
    }
    for (const groupId of before) {
      if (!groups.includes(groupId)) hide.push({ groupId, sessionId })
    }
  }
  return { show, hide }
}

/** 这一组里已经有标签显示（或正在新建）这个终端。 */
export function groupShowsTerminal(tabs: readonly TabInstance[], sessionId: string): boolean {
  return tabs.some(
    (tab) => tab.kind === "terminal" && (tabSessionIdsOf(tab).includes(sessionId) || creating.get(tab.id) === sessionId)
  )
}

export interface TerminalTabsPort {
  getGroup(groupId: string): { tabs: readonly TabInstance[] }
  open(
    groupId: string,
    kindId: string,
    options: { key?: string; title?: string; params?: Record<string, unknown>; activate?: boolean; position?: "end" }
  ): string | null
  close(groupId: string, tabId: string): void
  update(groupId: string, tabId: string, patch: { params?: Record<string, unknown> }): void
}

/** 把计划照到标签页上。title：终端显示的名字。 */
export function applyTerminalTabSync(
  plan: TerminalTabSyncPlan,
  tabs: TerminalTabsPort,
  title: (sessionId: string) => string | undefined
): void {
  for (const { groupId, sessionId } of plan.show) {
    if (groupShowsTerminal(tabs.getGroup(groupId).tabs, sessionId)) continue
    tabs.open(groupId, "terminal", {
      key: `term-session:${sessionId}`,
      title: title(sessionId),
      params: { sessionId },
      activate: false,
      position: "end",
    })
  }
  for (const { groupId, sessionId } of plan.hide) {
    for (const tab of tabs.getGroup(groupId).tabs) {
      if (tab.kind !== "terminal") continue
      const ids = tabSessionIdsOf(tab)
      if (!ids.includes(sessionId)) continue
      unbindTabOwner(groupId, sessionId)
      if (ids.length <= 1) {
        markTabDetaching(tab.id)
        tabs.close(groupId, tab.id)
        continue
      }
      const next = removeSessionsFromTree(splitTreeOf(tab), new Set([sessionId]))
      const rest = ids.filter((id) => id !== sessionId)
      tabs.update(groupId, tab.id, {
        params: { ...tab.params, sessionId: rest[0], splitTree: rest.length > 1 ? next : undefined },
      })
    }
  }
}
