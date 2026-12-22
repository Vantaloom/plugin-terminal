// 删会话前的关卡（L62）：会话名下还开着终端时先问用户——关闭这些终端 / 移出为用户级终端 / 取消；没有终端照旧直接删。

import type { ConversationDeleteGuard } from "@vantaloom/plugin-sdk/plugins/conversation-data/extension-points"
import type { TerminalSessionsService } from "../sessions/api"
import { terminalBelongsTo } from "../sessions/contract"

import { type DeleteTerminalsChoice, planDeleteChoice } from "./terminal-ownership"

export function conversationTerminalsDeleteGuard(
  sessions: () => Pick<TerminalSessionsService, "list" | "updateConversations">,
  ask: (conversationId: string, sessionIds: readonly string[]) => Promise<DeleteTerminalsChoice>
): ConversationDeleteGuard {
  return {
    id: "terminal-station.conversation-terminals",
    order: 10,
    beforeDelete: (conversationId) => {
      const service = sessions()
      const mine = service.list().filter((s) => terminalBelongsTo(s, conversationId))
      if (mine.length === 0) return {}
      return ask(
        conversationId,
        mine.map((s) => s.id)
      ).then((choice) => planDeleteChoice(choice, conversationId, mine, (id, change) => service.updateConversations(id, change)))
    },
  }
}
