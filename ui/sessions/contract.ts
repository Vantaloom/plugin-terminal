// 终端会话的纯函数与类型（不带 React / 运行时内核：别的插件的纯模块与单测直接加载）。

/** 改终端的所属会话：先 clear（清空 = 转成用户终端），再拿掉 remove，再加上 add。 */
export interface TerminalConversationChange {
  add?: readonly string[]
  remove?: readonly string[]
  clear?: boolean
}

/** 显示用的名字。 */
export function terminalName(session: { name?: string; autoName: string }): string {
  return session.name?.trim() || session.autoName
}

export function isLive(status: string): boolean {
  return status === "running"
}

/** 智能体终端 = 属于至少一个会话（L62）。 */
export function isAgentTerminal(session: { conversationIds: readonly string[] }): boolean {
  return session.conversationIds.length > 0
}

/** 这个终端属于这个会话。 */
export function terminalBelongsTo(session: { conversationIds: readonly string[] }, conversationId: string): boolean {
  return Boolean(conversationId) && session.conversationIds.includes(conversationId)
}

/** 归属改完之后的样子（与终端核心同一规则：先清空、再拿掉、再加上，不重复、保持顺序）。 */
export function applyConversationChange(
  current: readonly string[],
  change: TerminalConversationChange
): readonly string[] {
  const remove = new Set(change.remove ?? [])
  const out: string[] = []
  for (const id of change.clear ? [] : current) {
    if (id && !remove.has(id) && !out.includes(id)) out.push(id)
  }
  for (const id of change.add ?? []) {
    if (id && !out.includes(id)) out.push(id)
  }
  return out
}
