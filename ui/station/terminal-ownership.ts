// 终端归属在左轨「终端」里的规则（L62，纯函数，单测直接加载）：
//   · 拖进拖出「智能体终端」文件夹：拖出 = 转成用户终端；拖进 = 先选分给哪个会话；
//   · 删会话时名下还开着终端：选「关闭这些终端」/「移出为用户级终端」/ 取消，各自怎么删；
//   · 选会话的列表：全部会话平权（工程里的与普通的一样），按名字筛。

import type { ConversationDeletePlan } from "@vantaloom/plugin-sdk/plugins/conversation-data/extension-points"
import type { TerminalSession } from "../sessions/api"
import { isAgentTerminal, type TerminalConversationChange } from "../sessions/contract"

import { AGENT_TERMINALS_FOLDER_ID } from "./tree-filters"

export type TerminalOwnershipMove =
  /** 拖出了「智能体终端」：这些转成用户终端（清空归属）。 */
  | { kind: "to-user"; sessionIds: string[] }
  /** 用户终端拖进了「智能体终端」：先选会话再加进去。 */
  | { kind: "assign"; sessionIds: string[] }
  | { kind: "none" }

/**
 * 侧边栏里一次拖放对归属意味着什么。dragged：拖的那一行（单个终端或分屏组）里的终端；targetFolderId：落到的文件夹
 * （""= 文件夹外；`split:` 开头 = 拼进分屏，不改归属）。
 */
export function ownershipMoveForDrop(dragged: readonly TerminalSession[], targetFolderId: string): TerminalOwnershipMove {
  if (targetFolderId.startsWith("split:")) return { kind: "none" }
  if (targetFolderId === AGENT_TERMINALS_FOLDER_ID) {
    const users = dragged.filter((s) => !isAgentTerminal(s)).map((s) => s.id)
    return users.length > 0 ? { kind: "assign", sessionIds: users } : { kind: "none" }
  }
  const agents = dragged.filter(isAgentTerminal).map((s) => s.id)
  return agents.length > 0 ? { kind: "to-user", sessionIds: agents } : { kind: "none" }
}

export type DeleteTerminalsChoice = "cancel" | "close" | "move-out"

/**
 * 删会话时对它名下终端的选择 → 删除计划（null = 不删）：
 *   · 取消：不删；
 *   · 关闭这些终端：照旧删（宿主关会话时结束只属于它的终端，共用的只离开它）；有共用的活下来时保留它们占着的文件；
 *   · 移出为用户级终端：先把这个会话从它们的归属里拿掉（有一个失败就不删，原因服务已经提示），删的时候保留它们占着的文件。
 */
export async function planDeleteChoice(
  choice: DeleteTerminalsChoice,
  conversationId: string,
  terminals: readonly TerminalSession[],
  updateConversations: (id: string, change: TerminalConversationChange) => Promise<void>
): Promise<ConversationDeletePlan | null> {
  switch (choice) {
    case "cancel":
      return null
    case "close":
      return { keepFilesInUse: terminals.some((s) => s.conversationIds.some((c) => c !== conversationId)) }
    case "move-out": {
      const results = await Promise.allSettled(
        terminals.map((s) => updateConversations(s.id, { remove: [conversationId] }))
      )
      return results.every((r) => r.status === "fulfilled") ? { keepFilesInUse: true } : null
    }
  }
}

export interface PickableConversation {
  id: string
  title: string
  projectTitle?: string
  machine?: string
}

function normalizeMachine(machine?: string): string {
  return machine && machine !== "local" ? machine : "local"
}

/** 选会话的列表：去掉 exclude 里的，按机器匹配（targetMachine 为 null 表示跨多机不兼容 → 空），再按名字（或工程名）筛。 */
export function pickableConversations<T extends PickableConversation>(
  records: readonly T[],
  query: string,
  exclude: ReadonlySet<string>,
  targetMachine?: string | null
): T[] {
  if (targetMachine === null) return []
  const expectedMachine = targetMachine !== undefined ? normalizeMachine(targetMachine) : undefined
  const q = query.trim().toLowerCase()
  return records.filter(
    (r) =>
      !exclude.has(r.id) &&
      (expectedMachine === undefined || normalizeMachine(r.machine) === expectedMachine) &&
      (!q || r.title.toLowerCase().includes(q) || Boolean(r.projectTitle?.toLowerCase().includes(q)))
  )
}
