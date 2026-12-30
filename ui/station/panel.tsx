import { useUiState, decodeStringList } from "@vantaloom/plugin-sdk/plugins/settings/api"
import * as React from "react"
import {
  CircleStopIcon,
  FolderPlusIcon,
  MessageSquareIcon,
  PlayIcon,
  PlusIcon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { DropdownMenuItem } from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { useShellState, useWorkbench } from "@vantaloom/workbench-kernel"

import { useConversations } from "@vantaloom/plugin-sdk/plugins/conversation-data/api"
import {
  FOLDER_ANCHOR_X,
  folderTreeNode,
  PanelHeaderSeam,
  Section,
  TREE_DOT_X,
  TreeList,
  type TreeNode,
  useFlyoutRetain,
  useSavedView,
  ViewMenu,
} from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { isLive, type TerminalSession, terminalName } from "../sessions/api"
import { FOLDER_TREE_DRAG_ATTRS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { compareText } from "@vantaloom/plugin-sdk/shared/collate"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { fileTokenRaw } from "@vantaloom/plugin-sdk/plugins/composer/prompt-tokens"
import { collectFolderSubtreeIds } from "@vantaloom/plugin-sdk/plugins/drag-drop/api"

import { NS } from "./i18n"
import { openMembersDialog } from "./conversation-dialogs"
import { NewTerminalButton } from "./new-menu"
import {
  cancelSplit,
  deleteTerminalFolder,
  type TerminalFolder,
  upsertTerminalFolder,
  useSplits,
  useTerminalOrg,
} from "./store"
import { SplitRow, TerminalRow } from "./terminal-rows"
import { terminalIdOf, terminalRoute, useOpenTerminal, useTerminals } from "./terminals"
import {
  AGENT_TERMINALS_FOLDER_ID,
  assembleTopLevelUnits,
  buildTerminalViewConfig,
  passesTerminalFilters,
  resolveSafeTerminalFolderParents,
  type TopLevelUnit,
} from "./tree-filters"
import { useTerminalStationDnd } from "./use-terminal-station-dnd"

export function TerminalsInnerPanel() {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const shell = useShellState()
  const retainBlank = useFlyoutRetain()
  const terminals = useTerminals()
  const conversations = useConversations()
  const splits = useSplits()
  const org = useTerminalOrg()
  const openTerminal = useOpenTerminal()
  const viewConfig = React.useMemo(() => buildTerminalViewConfig(_t), [_t])
  const [view, setView] = useSavedView(viewConfig)
  const currentId = terminalIdOf(shell.currentRoute)
  const [collapsedSplits, setCollapsedSplits] = useExpansion("collapsedSplits")
  // 「智能体终端」默认展开（和用户文件夹一样可以收起）。
  const [openFolders, setOpenFolders] = useExpansion("folders", [AGENT_TERMINALS_FOLDER_ID])

  const sortedFolders = React.useMemo(
    () =>
      [...org.folders].sort(
        (a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0) || compareText(a.name, b.name)
      ),
    [org.folders]
  )
  const safeFolderParents = React.useMemo(
    () => resolveSafeTerminalFolderParents(sortedFolders),
    [sortedFolders]
  )
  const validFolderIds = React.useMemo(
    () => new Set(sortedFolders.map((f) => f.id)),
    [sortedFolders]
  )

  const filteredTerminals = React.useMemo(
    () => terminals.filter((session) => passesTerminalFilters(session, view.filters, view.revealChildren)),
    [terminals, view.filters, view.revealChildren]
  )

  const units = React.useMemo(
    () =>
      assembleTopLevelUnits({
        filteredTerminals,
        splits,
        placements: org.placements,
        validFolderIds,
        sort: view.sort,
      }),
    [filteredTerminals, org.placements, splits, validFolderIds, view.sort]
  )

  const toggleFolder = React.useCallback((id: string) => {
    setOpenFolders((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [setOpenFolders])

  const { openSessionInTabs, handleUnitSidebarDrop, handleFolderSidebarDrop } = useTerminalStationDnd({
    terminals,
    splits,
    units,
    sortedFolders,
    safeFolderParents,
    view,
    setView,
    setOpenFolders,
    setCollapsedSplits,
  })

  const renderLeafNode = React.useCallback(
    (session: TerminalSession, section: string, folderId: string, inSplitId?: string): TreeNode => {
      const name = terminalName(session)
      const live = isLive(session.status)
      return {
        key: session.id,
        anchorX: TREE_DOT_X,
        anchorHalf: 3,
        makeWaySlot: {
          scope: "terminals",
          rowKind: "item",
          id: session.id,
          section,
          folderId,
        },
        row: (
          <TerminalRow
            session={session}
            conversations={session.conversationIds.map((id) => conversations.get(id).record.title)}
            onShowConversations={() => openMembersDialog(session.id)}
            active={session.id === currentId}
            appearance={view.appearance}
            section={section}
            folderId={folderId}
            onOpen={() => ctx.shell.navigate(terminalRoute(session.id))}
            buildDragPayload={() => ({
              id: session.id,
              title: name,
              iconKind: live ? "dot-live" : "dot-idle",
              sidebarScope: "terminals",
              sidebarNodeKind: "item",
              section,
              folderId,
              running: live,
              composerToken: fileTokenRaw(session.cwd),
              canDropOnTabs: true,
              tabDropLabel: _t("drag.openInTab"),
              onDropToTabs: (groupId) => openSessionInTabs(groupId, [session.id]),
              terminalSplitSessionIds: [session.id],
              onDropInSidebar: (target) => handleUnitSidebarDrop(session.id, session.id, inSplitId, target),
            })}
          />
        ),
      }
    },
    [_t, conversations, ctx.shell, currentId, handleUnitSidebarDrop, openSessionInTabs, view.appearance]
  )

  const renderUnitNode = React.useCallback(
    (unit: TopLevelUnit, section: string): TreeNode => {
      if (unit.kind === "single" && unit.session) {
        return renderLeafNode(unit.session, section, unit.folderId)
      }
      const split = unit.split!
      const members = unit.members!
      const splitKey = `split:${split.id}`
      const names = members.map(terminalName).join(" · ")
      const open = !collapsedSplits.has(split.id)
      const memberIds = members.map((m) => m.id)

      return {
        key: splitKey,
        anchorX: FOLDER_ANCHOR_X,
        anchorHalf: 8,
        open,
        dropFolder: { scope: "terminals", id: splitKey },
        makeWaySlot: {
          scope: "terminals",
          rowKind: "item",
          id: splitKey,
          section,
          folderId: unit.folderId,
        },
        row: (
          <SplitRow
            splitId={split.id}
            names={names}
            count={members.length}
            open={open}
            section={section}
            folderId={unit.folderId}
            onToggle={() =>
              setCollapsedSplits((current) => {
                const next = new Set(current)
                if (next.has(split.id)) next.delete(split.id)
                else next.add(split.id)
                return next
              })
            }
            onUnsplit={() => cancelSplit(split.id)}
            buildDragPayload={() => ({
              id: splitKey,
              title: names,
              iconKind: "split",
              sidebarScope: "terminals",
              sidebarNodeKind: "item",
              section,
              folderId: unit.folderId,
              running: unit.running,
              forbiddenFolderIds: new Set([splitKey]),
              canDropOnTabs: true,
              tabDropLabel: _t("drag.openInTab"),
              onDropToTabs: (groupId) => openSessionInTabs(groupId, memberIds),
              terminalSplitSessionIds: memberIds,
              onDropInSidebar: (target) => handleUnitSidebarDrop(splitKey, undefined, undefined, target),
            })}
          />
        ),
        children: members.map((m) => renderLeafNode(m, "folder", splitKey, split.id)),
      }
    },
    [_t, collapsedSplits, handleUnitSidebarDrop, openSessionInTabs, renderLeafNode]
  )

  const folderTree = React.useMemo(() => {
    if (sortedFolders.length === 0) return [] as TreeNode[]
    const childrenByParent = new Map<string, TerminalFolder[]>()
    for (const f of sortedFolders) {
      const pid = safeFolderParents.get(f.id) ?? ""
      const arr = childrenByParent.get(pid) ?? []
      arr.push(f)
      childrenByParent.set(pid, arr)
    }

    const buildFolder = (folder: TerminalFolder): { node: TreeNode; totalCount: number } => {
      const subFolders = childrenByParent.get(folder.id) ?? []
      const builtSubs = subFolders.map(buildFolder)
      const directUnits = units.filter((u) => u.folderId === folder.id)
      const directSessionCount = directUnits.reduce(
        (acc, u) => acc + (u.kind === "split" ? (u.members?.length ?? 0) : 1),
        0
      )
      const totalCount = directSessionCount + builtSubs.reduce((acc, item) => acc + item.totalCount, 0)
      const parentId = safeFolderParents.get(folder.id) ?? ""

      const node = folderTreeNode({
        id: folder.id,
        name: folder.name,
        parentFolderId: parentId,
        scope: "terminals",
        open: openFolders.has(folder.id),
        onToggle: () => toggleFolder(folder.id),
        onRename: (newName) => {
          upsertTerminalFolder(newName, folder.id)
          ctx.shell.record("terminal", `重命名终端文件夹 -> ${newName}`)
        },
        onCreateSubfolder: () => {
          const subName = _t("action.newFolderName", { n: sortedFolders.length + 1 })
          const created = upsertTerminalFolder(subName, undefined, { parentFolderId: folder.id })
          setOpenFolders((prev) => {
            const next = new Set(prev)
            next.add(folder.id)
            next.add(created.id)
            return next
          })
        },
        onDelete: () => {
          deleteTerminalFolder(folder.id)
          ctx.shell.record("terminal", `删除终端文件夹 -> ${folder.name}`)
        },
        buildDragPayload: () => ({
          id: folder.id,
          title: folder.name,
          iconKind: "folder",
          sidebarScope: "terminals",
          sidebarNodeKind: "folder",
          section: "folder-list",
          folderId: parentId,
          forbiddenFolderIds: collectFolderSubtreeIds(folder.id, sortedFolders),
          onDropInSidebar: (target) => handleFolderSidebarDrop(folder, target),
        }),
        members: [
          ...builtSubs.map((s) => s.node),
          ...directUnits.map((u) => renderUnitNode(u, "folder")),
        ],
        count: totalCount,
      })
      return { node, totalCount }
    }

    return (childrenByParent.get("") ?? []).map((f) => buildFolder(f).node)
  }, [_t, ctx.shell, handleFolderSidebarDrop, openFolders, renderUnitNode, safeFolderParents, sortedFolders, toggleFolder, units])

  // 固定的「智能体终端」（L62）：会话里的终端都在这里；拖出去 = 转成用户终端，用户终端拖进来 = 选分给哪个会话。
  // 不能改名、删、拖；「显示会话中的终端」关掉时整个不显示；一个终端都没有时也不显示。
  const agentFolder = React.useMemo(() => {
    if (!view.revealChildren || terminals.length === 0) return null
    const agentUnits = units.filter((u) => u.folderId === AGENT_TERMINALS_FOLDER_ID)
    return folderTreeNode({
      id: AGENT_TERMINALS_FOLDER_ID,
      name: _t("folder.agentTerminals"),
      scope: "terminals",
      open: openFolders.has(AGENT_TERMINALS_FOLDER_ID),
      onToggle: () => toggleFolder(AGENT_TERMINALS_FOLDER_ID),
      members: agentUnits.map((u) => renderUnitNode(u, "folder")),
      count: agentUnits.reduce((acc, u) => acc + (u.kind === "split" ? (u.members?.length ?? 0) : 1), 0),
    })
  }, [_t, openFolders, renderUnitNode, terminals.length, toggleFolder, units, view.revealChildren])
  const topFolders = React.useMemo(
    () => (agentFolder ? [agentFolder, ...folderTree] : folderTree),
    [agentFolder, folderTree]
  )

  const looseUnits = React.useMemo(() => units.filter((u) => !u.folderId), [units])
  const runningLoose = React.useMemo(() => looseUnits.filter((u) => u.running), [looseUnits])
  const endedLoose = React.useMemo(() => looseUnits.filter((u) => !u.running), [looseUnits])
  const rowGap = "space-y-0.5"

  const createTopFolder = () => {
    const name = _t("action.newFolderName", { n: sortedFolders.length + 1 })
    const folder = upsertTerminalFolder(name)
    setOpenFolders((prev) => new Set(prev).add(folder.id))
    ctx.shell.record("terminal", `新建终端文件夹 -> ${name}`)
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PanelHeaderSeam title={_t("title")}>
        <NewTerminalButton open={openTerminal} />
        <ViewMenu
          config={viewConfig}
          view={view}
          onChange={setView}
          childrenLabel={_t("view.showConversationTerminals")}
          childrenIcon={MessageSquareIcon}
        >
          <DropdownMenuItem onSelect={createTopFolder}>
            <FolderPlusIcon className="text-muted-foreground" />
            <span className="flex-1">{_t("action.newFolder")}</span>
          </DropdownMenuItem>
        </ViewMenu>
      </PanelHeaderSeam>

      <ContextMenu onOpenChange={retainBlank}>
        <ContextMenuTrigger asChild>
          <div
            {...{ [FOLDER_TREE_DRAG_ATTRS.sidebar]: "terminals" }}
            className="vtl-scrollbar-hidden min-h-0 flex-1 overflow-y-auto pr-1"
          >
            {topFolders.length > 0 ? (
              <div className={cn("mb-1.5 px-0", rowGap)}>
                <TreeList nodes={topFolders} gapClassName={rowGap} />
              </div>
            ) : null}

            {terminals.length === 0 && topFolders.length === 0 ? (
              <EmptyState compact description={_t("empty.noTerminals")} className="min-h-40" />
            ) : filteredTerminals.length === 0 && topFolders.length === 0 ? (
              <EmptyState compact description={_t("empty.noMatches")} className="min-h-40" />
            ) : (
              <>
                {runningLoose.length > 0 ? (
                  <Section
                    icon={<PlayIcon />}
                    label={_t("state.running")}
                    count={runningLoose.reduce((sum, u) => sum + (u.kind === "split" ? (u.members?.length ?? 0) : 1), 0)}
                  >
                    <TreeList nodes={runningLoose.map((u) => renderUnitNode(u, "loose"))} gapClassName={rowGap} />
                  </Section>
                ) : null}
                {endedLoose.length > 0 ? (
                  <Section
                    icon={<CircleStopIcon />}
                    label={_t("state.exited")}
                    count={endedLoose.reduce((sum, u) => sum + (u.kind === "split" ? (u.members?.length ?? 0) : 1), 0)}
                  >
                    <TreeList nodes={endedLoose.map((u) => renderUnitNode(u, "loose"))} gapClassName={rowGap} />
                  </Section>
                ) : null}
              </>
            )}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "terminal.panel" }} className={MENU_CONTENT_CLASS}>
          <ContextMenuItem onSelect={() => openTerminal({})}>
            <PlusIcon />
            {_t("action.newTerminal")}
          </ContextMenuItem>
          <ContextMenuItem onSelect={createTopFolder}>
            <FolderPlusIcon />
            {_t("action.newFolder")}
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    </div>
  )
}

const expansion = { namespace: "builtin.terminal-station.expansion", backendOnly: true }
function useExpansion(key: string, initial: readonly string[] = []) {
  const [ids, change] = useUiState(expansion, key, raw => raw === undefined ? initial : decodeStringList(raw))
  const set = React.useCallback<React.Dispatch<React.SetStateAction<ReadonlySet<string>>>>(next => {
    change(current => [...(typeof next === "function" ? next(new Set(current)) : next)])
  }, [change])
  return [React.useMemo(() => new Set(ids), [ids]), set] as const
}
