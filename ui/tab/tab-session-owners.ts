import { decodeSplit } from "../split-tree"
import type { TabInstance } from "@vantaloom/workbench-kernel"

import type { TerminalSession, TerminalSessionsService } from "../sessions/api"
import { listSplitSessionIds, type SplitTreeNode } from "../split-tree"

// 哪个终端标签「拥有」哪个终端：按组（= 会话）分开记——同一个终端可以同时在几个会话的标签页里（L62），每个会话各有一个标签拥有它；
// 同一组里再开一个指着它的标签（复制标签）就另起一个终端。
const owners = new Map<string, string>()
/** 标签 id → 它正在新建的终端 id。 */
export const creating = new Map<string, string>()
/** 归属同步关掉的标签（终端离开了这个会话）：关它不能把终端结束掉。 */
const detaching = new Set<string>()

const ownerKey = (groupId: string, sessionId: string) => `${groupId}\u0000${sessionId}`

export function ownerOf(groupId: string, sessionId: string): string | undefined {
  return owners.get(ownerKey(groupId, sessionId))
}

export function bindTabOwner(groupId: string, sessionId: string, tabId: string): void {
  owners.set(ownerKey(groupId, sessionId), tabId)
}

export function unbindTabOwner(groupId: string, sessionId: string): void {
  owners.delete(ownerKey(groupId, sessionId))
}

export function markTabDetaching(tabId: string): void {
  detaching.add(tabId)
}

/** 这个标签是归属同步关掉的（只拿走一次）。 */
export function consumeTabDetaching(tabId: string): boolean {
  return detaching.delete(tabId)
}

export function sessionIdOf(tab: TabInstance): string | undefined {
  return typeof tab.params?.sessionId === "string" ? tab.params.sessionId : undefined
}

export function splitTreeOf(tab: TabInstance): SplitTreeNode | null {
  const raw = tab.params?.splitTree as SplitTreeNode | undefined
  if (raw && typeof raw === "object" && "kind" in raw) {
    return decodeSplit(raw)
  }
  const single = sessionIdOf(tab)
  return single ? { kind: "leaf", sessionId: single } : null
}

export function tabSessionIdsOf(tab: TabInstance): string[] {
  const tree = splitTreeOf(tab)
  if (tree) return listSplitSessionIds(tree)
  const single = sessionIdOf(tab)
  return single ? [single] : []
}

/** 标签离开它的组时放开它拥有的终端，给回这些终端 id（别的标签拥有的不算）。 */
export function releaseTabSessions(tab: TabInstance, groupId: string): string[] {
  const ids = tabSessionIdsOf(tab)
  const pending = creating.get(tab.id)
  if (pending && !ids.includes(pending)) ids.push(pending)
  creating.delete(tab.id)

  const released: string[] = []
  for (const id of ids) {
    const owner = ownerOf(groupId, id)
    if (owner && owner !== tab.id) continue
    unbindTabOwner(groupId, id)
    released.push(id)
  }
  return released
}

export function resetTerminalTabOwners(): void {
  owners.clear()
  creating.clear()
  detaching.clear()
}

/**
 * 一个终端离开某个会话的标签页（关标签、拿掉分屏里的一栏）之后怎么办：
 *   · gone：终端已经没了；
 *   · leave：它还属于别的会话——只让它离开这个会话（L62），别的会话照常用；
 *   · keep：它属于别的会话、本来就不属于这个会话——什么都不做；
 *   · close：只属于这个会话（或谁都不属于）——结束它（关标签 = 关终端，今天的行为）。
 * 这个会话里还有别的标签在显示它时不走到这里（换个标签拥有它）。
 */
export function terminalLeaveAction(
  session: Pick<TerminalSession, "conversationIds"> | undefined,
  groupId: string
): "gone" | "leave" | "keep" | "close" {
  if (!session) return "gone"
  if (session.conversationIds.some((c) => c !== groupId)) {
    return session.conversationIds.includes(groupId) ? "leave" : "keep"
  }
  return "close"
}

/** 按 terminalLeaveAction 处理一个离开了这个会话标签页的终端。给回结束掉的终端 id（或 undefined）。 */
export function letGoOfTerminal(
  sessionId: string,
  groupId: string,
  sessionsService: Pick<TerminalSessionsService, "get" | "close" | "updateConversations">
): string | undefined {
  const sess = sessionsService.get(sessionId)
  switch (terminalLeaveAction(sess, groupId)) {
    case "leave":
      // 失败时服务已经提示了原因，终端照旧属于这个会话。
      void sessionsService.updateConversations(sessionId, { remove: [groupId] }).catch(() => {})
      return undefined
    case "close":
      sessionsService.close(sessionId)
      return sessionId
    default:
      return undefined
  }
}

/**
 * Detaches `detachedIds` from `tabId` (on pane remove or unsplit-all): a terminal another terminal tab of the same group
 * still shows moves to that tab; otherwise it leaves this conversation (letGoOfTerminal). Returns the ids it ended.
 */
export function detachTabSessions(
  tabId: string,
  groupId: string,
  detachedIds: readonly string[],
  tabsService: { getGroup(gid: string): { tabs: readonly TabInstance[] } },
  sessionsService: Pick<TerminalSessionsService, "get" | "close" | "updateConversations">
): string[] {
  const closed: string[] = []
  for (const id of detachedIds) {
    const alternate = tabsService
      .getGroup(groupId)
      .tabs.find((candidate) => candidate.id !== tabId && candidate.kind === "terminal" && tabSessionIdsOf(candidate).includes(id))
    if (alternate) {
      bindTabOwner(groupId, id, alternate.id)
      continue
    }
    unbindTabOwner(groupId, id)
    const ended = letGoOfTerminal(id, groupId, sessionsService)
    if (ended) closed.push(ended)
  }
  return closed
}
