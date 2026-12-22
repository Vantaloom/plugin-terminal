import * as React from "react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import type { SidebarDropTarget } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import type { ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { type TerminalSession, terminalName, useTerminalSessions } from "../sessions/api"
import {
  collectFolderSubtreeIds,
  computeReorderedSortOrders,
} from "@vantaloom/plugin-sdk/shared/workbench-drag"

import {
  addToSplit,
  leaveSplit,
  setTerminalItemPlacement,
  type TerminalFolder,
  type TerminalSplit,
  upsertTerminalFolder,
} from "./store"
import { openAssignDialog } from "./conversation-dialogs"
import { ownershipMoveForDrop } from "./terminal-ownership"
import { AGENT_TERMINALS_FOLDER_ID, type TopLevelUnit } from "./tree-filters"

export interface UseTerminalStationDndOptions {
  terminals: readonly TerminalSession[]
  splits: readonly TerminalSplit[]
  units: readonly TopLevelUnit[]
  sortedFolders: readonly TerminalFolder[]
  safeFolderParents: ReadonlyMap<string, string>
  view: ViewState
  setView: React.Dispatch<React.SetStateAction<ViewState>>
  setOpenFolders: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>
  setCollapsedSplits: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>
}

export function useTerminalStationDnd({
  terminals,
  splits,
  units,
  sortedFolders,
  safeFolderParents,
  view,
  setView,
  setOpenFolders,
  setCollapsedSplits,
}: UseTerminalStationDndOptions) {
  const ctx = useWorkbench()
  const service = useTerminalSessions()

  // 拖进某个会话的标签页 = 加进那个会话（L62 / L64：它的智能体从此能用这个终端）。
  const openSessionInTabs = React.useCallback(
    (groupId: string, sessionIds: readonly string[]) => {
      if (sessionIds.length === 0) return
      ctx.tabs.ensureGroup(groupId)
      ctx.tabs.setPaneOpen(true)
      if (!ctx.tabs.getLayout().fits) {
        ctx.tabs.setPeek(true)
      }
      for (const sid of sessionIds) {
        const s = terminals.find((t) => t.id === sid)
        ctx.tabs.open(groupId, "terminal", {
          key: `term-session:${sid}`,
          title: s ? terminalName(s) : undefined,
          params: { sessionId: sid },
        })
        if (s && !s.conversationIds.includes(groupId)) {
          void service.updateConversations(sid, { add: [groupId] }).catch(() => {})
        }
      }
    },
    [ctx.tabs, service, terminals]
  )

  const handleUnitSidebarDrop = React.useCallback(
    (
      draggedKey: string,
      draggedSessionId: string | undefined,
      wasInSplitId: string | undefined,
      target: SidebarDropTarget
    ) => {
      // 归属（L62）：拖出「智能体终端」= 转成用户终端；用户终端拖进去 = 先选分给哪个会话（摆放不动，选好后它自己进文件夹）。
      const targetFolder =
        target.kind === "folder"
          ? target.folderId
          : target.kind === "outside-folder"
            ? ""
            : target.kind === "reorder" && target.rowKind === "item"
              ? target.section === "folder"
                ? target.folderId
                : ""
              : null
      if (targetFolder !== null) {
        const draggedIds = draggedSessionId
          ? [draggedSessionId]
          : (splits.find((sp) => `split:${sp.id}` === draggedKey)?.members ?? [])
        const dragged = draggedIds
          .map((id) => terminals.find((t) => t.id === id))
          .filter((t): t is TerminalSession => Boolean(t))
        const move = ownershipMoveForDrop(dragged, targetFolder)
        if (move.kind === "assign") {
          openAssignDialog(move.sessionIds)
          return
        }
        if (move.kind === "to-user") {
          for (const id of move.sessionIds) {
            void service.updateConversations(id, { clear: true }).catch(() => {})
          }
        }
      }
      // 「智能体终端」不是摆放用的文件夹：在里面只记排序。
      const placeIn = (folderId: string) => (folderId === AGENT_TERMINALS_FOLDER_ID ? {} : { folderId })

      if (target.kind === "folder") {
        if (target.folderId.startsWith("split:")) {
          const targetSplitId = target.folderId.slice("split:".length)
          const targetSplit = splits.find((s) => s.id === targetSplitId)
          const anchor = targetSplit?.members[targetSplit.members.length - 1]
          if (anchor && draggedSessionId && !targetSplit!.members.includes(draggedSessionId)) {
            addToSplit(anchor, draggedSessionId, "right")
            setCollapsedSplits((prev) => {
              const next = new Set(prev)
              next.delete(targetSplitId)
              return next
            })
          }
          return
        }

        if (wasInSplitId && draggedSessionId) {
          leaveSplit(draggedSessionId)
        }
        const siblings = units
          .filter((u) => u.folderId === target.folderId)
          .map((u) => ({ id: u.key, sortOrder: u.sortOrder }))
        const updates = computeReorderedSortOrders(siblings, draggedKey, null, "after")
        for (const u of updates) {
          setTerminalItemPlacement(u.id, {
            ...(u.id === draggedKey ? placeIn(target.folderId) : {}),
            sortOrder: u.sortOrder,
          })
        }
        setOpenFolders((prev) => new Set(prev).add(target.folderId))
        return
      }

      if (target.kind === "outside-folder") {
        if (wasInSplitId && draggedSessionId) {
          leaveSplit(draggedSessionId)
        }
        const siblings = units
          .filter((u) => !u.folderId)
          .map((u) => ({ id: u.key, sortOrder: u.sortOrder }))
        const updates = computeReorderedSortOrders(siblings, draggedKey, null, "after")
        for (const u of updates) {
          setTerminalItemPlacement(u.id, {
            ...(u.id === draggedKey ? { folderId: "" } : {}),
            sortOrder: u.sortOrder,
          })
        }
        return
      }

      if (target.kind === "reorder" && target.rowKind === "item") {
        if (target.folderId.startsWith("split:")) {
          const targetSplitId = target.folderId.slice("split:".length)
          if (draggedSessionId && wasInSplitId !== targetSplitId) {
            addToSplit(
              target.targetId,
              draggedSessionId,
              target.placement === "before" ? "left" : "right"
            )
          }
          return
        }

        if (wasInSplitId && draggedSessionId) {
          leaveSplit(draggedSessionId)
        }
        const nextFolderId = target.section === "folder" ? target.folderId : ""
        const siblings = units
          .filter((u) => u.folderId === nextFolderId)
          .map((u) => ({ id: u.key, sortOrder: u.sortOrder }))
        const updates = computeReorderedSortOrders(
          siblings,
          draggedKey,
          target.targetId,
          target.placement
        )
        for (const u of updates) {
          setTerminalItemPlacement(u.id, {
            ...(u.id === draggedKey ? placeIn(nextFolderId) : {}),
            sortOrder: u.sortOrder,
          })
        }
        if (view.sort !== "manual") {
          setView((prev) => ({ ...prev, sort: "manual" }))
        }
      }
    },
    [service, setCollapsedSplits, setOpenFolders, setView, splits, terminals, units, view.sort]
  )

  const handleFolderSidebarDrop = React.useCallback(
    (folder: TerminalFolder, target: SidebarDropTarget) => {
      const forbidden = collectFolderSubtreeIds(folder.id, sortedFolders)
      const byId = new Map(sortedFolders.map((f) => [f.id, f]))

      if (target.kind === "folder") {
        if (target.folderId.startsWith("split:") || forbidden.has(target.folderId)) return
        const siblings = sortedFolders.filter(
          (f) => (safeFolderParents.get(f.id) ?? "") === target.folderId
        )
        const updates = computeReorderedSortOrders(siblings, folder.id, null, "after")
        for (const u of updates) {
          const ex = byId.get(u.id)
          if (!ex) continue
          upsertTerminalFolder(ex.name, ex.id, {
            parentFolderId: u.id === folder.id ? target.folderId : safeFolderParents.get(u.id) ?? "",
            sortOrder: u.sortOrder,
          })
        }
        setOpenFolders((prev) => new Set(prev).add(target.folderId))
        return
      }

      if (target.kind === "outside-folder") {
        const siblings = sortedFolders.filter(
          (f) => (safeFolderParents.get(f.id) ?? "") === ""
        )
        const updates = computeReorderedSortOrders(siblings, folder.id, null, "after")
        for (const u of updates) {
          const ex = byId.get(u.id)
          if (!ex) continue
          upsertTerminalFolder(ex.name, ex.id, {
            parentFolderId: "",
            sortOrder: u.sortOrder,
          })
        }
        return
      }

      if (target.kind === "reorder" && target.rowKind === "folder") {
        const nextParent = target.folderId
        if (nextParent.startsWith("split:") || (nextParent && forbidden.has(nextParent))) return
        const siblings = sortedFolders.filter(
          (f) => (safeFolderParents.get(f.id) ?? "") === nextParent
        )
        const updates = computeReorderedSortOrders(
          siblings,
          folder.id,
          target.targetId,
          target.placement
        )
        for (const u of updates) {
          const ex = byId.get(u.id)
          if (!ex) continue
          upsertTerminalFolder(ex.name, ex.id, {
            parentFolderId: u.id === folder.id ? nextParent : safeFolderParents.get(u.id) ?? "",
            sortOrder: u.sortOrder,
          })
        }
      }
    },
    [safeFolderParents, setOpenFolders, sortedFolders]
  )

  return {
    openSessionInTabs,
    handleUnitSidebarDrop,
    handleFolderSidebarDrop,
  }
}
