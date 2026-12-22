// 终端标签：支持单终端以及长按拖拽终端投递进来形成的自定义二维分屏树。
// 关掉标签页（×、中键、Alt+W、右键关闭）时自动停止该标签页独占的终端会话，不再残留后台孤儿进程。

import * as React from "react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import {
  type OpenTabOptions,
  type TabInstance,
  type TabRenderProps,
  useWorkbench,
} from "@vantaloom/workbench-kernel"

import { useConversation } from "@vantaloom/plugin-sdk/plugins/conversation-data/api"
import {
  type TerminalCreateOptions,
  type TerminalSession,
  terminalName,
  useTerminalSession,
  useTerminalSessions,
} from "../sessions/api"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { PanelLoadingState } from "@vantaloom/plugin-sdk/shared/loading-state"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { TabHeader, TabHeaderTitle } from "@vantaloom/plugin-sdk/shared/tab-header"
import {
  listSplitSessionIds,
  pruneSplitTree,
  removeSessionsFromTree,
  type SplitTreeNode,
  splitTreeAtLeaf,
  updateSplitBranchRatio,
} from "../split-tree"

import { TERMINAL_EVENTS, TERMINAL_HOST_DROP_ATTR } from "./extension-points"
import { NS } from "./i18n"
import {
  bindTabOwner,
  creating,
  detachTabSessions,
  ownerOf,
  releaseTabSessions,
  resetTerminalTabOwners,
  sessionIdOf,
  splitTreeOf,
  tabSessionIdsOf,
  unbindTabOwner,
} from "./tab-session-owners"
import { TabSplitNodeView, TerminalProfileMenuContent } from "./tab-split-view"

export {
  bindTabOwner,
  detachTabSessions,
  releaseTabSessions,
  resetTerminalTabOwners,
  sessionIdOf,
  splitTreeOf,
  TerminalProfileMenuContent,
  tabSessionIdsOf,
}

function normalizeMachine(machine?: string): string {
  return machine && machine !== "local" ? machine : "local"
}

export function TerminalLauncherRowMenu({
  groupId,
  openTab,
  row,
}: {
  groupId: string
  openTab: (options?: Omit<OpenTabOptions, "replace">) => void
  row: React.ReactElement
}) {
  const service = useTerminalSessions()
  const { record } = useConversation(groupId)

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{row}</DropdownMenuTrigger>
      <DropdownMenuContent align="start" className={MENU_CONTENT_CLASS}>
        <TerminalProfileMenuContent
          machine={record.machine}
          scopedToConversation
          open={(opts?: TerminalCreateOptions) => {
            const created = service.create(groupId, {
              ...(record.machine ? { machine: record.machine } : {}),
              ...(opts ?? {}),
            })
            openTab({ params: { sessionId: created.id } })
          }}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function useTabPrimarySession(
  tab: TabInstance,
  groupId: string,
  convMachine?: string
): TerminalSession | undefined {
  const ctx = useWorkbench()
  const service = useTerminalSessions()
  const wanted = sessionIdOf(tab)
  const session = useTerminalSession(wanted)
  const owner = wanted ? ownerOf(groupId, wanted) : undefined
  const usable = Boolean(session && (!owner || owner === tab.id))

  React.useEffect(() => {
    if (usable && wanted) {
      bindTabOwner(groupId, wanted, tab.id)
      creating.delete(tab.id)
      return
    }
    let id = creating.get(tab.id)
    if (!id || !service.get(id)) {
      const like = wanted ? service.get(wanted) : undefined
      const initOpts: TerminalCreateOptions = like
        ? {
            cwd: like.cwd,
            command: like.command,
            shell: like.shell,
            machine: like.machine ?? convMachine,
            machineName: like.machineName,
          }
        : {
            shell: typeof tab.params?.shell === "string" ? tab.params.shell : undefined,
            machine:
              typeof tab.params?.machine === "string"
                ? tab.params.machine
                : convMachine,
            machineName: typeof tab.params?.machineName === "string" ? tab.params.machineName : undefined,
          }
      id = service.create(groupId, initOpts).id
      creating.set(tab.id, id)
    }
    bindTabOwner(groupId, id, tab.id)
    ctx.tabs.update(groupId, tab.id, { params: { ...tab.params, sessionId: id } })
  }, [convMachine, ctx, service, groupId, tab.id, tab.params, usable, wanted])

  return usable ? session : undefined
}

function useAllSessionsMap(): ReadonlyMap<string, TerminalSession> {
  const service = useTerminalSessions()
  const list = React.useSyncExternalStore(service.subscribe, service.list, service.list)
  return React.useMemo(() => new Map(list.map((s) => [s.id, s])), [list])
}

export function TerminalTabView({ tab, groupId, active }: TabRenderProps) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const service = useTerminalSessions()
  const { record } = useConversation(groupId)
  const primarySession = useTabPrimarySession(tab, groupId, record.machine)
  const sessionsById = useAllSessionsMap()

  const aliveSet = React.useMemo(() => new Set(sessionsById.keys()), [sessionsById])
  const rawTree = splitTreeOf(tab)
  const tree = React.useMemo(() => {
    const pruned = pruneSplitTree(rawTree, aliveSet)
    if (pruned) return pruned
    return primarySession ? ({ kind: "leaf", sessionId: primarySession.id } as SplitTreeNode) : null
  }, [aliveSet, primarySession, rawTree])

  const leafIds = React.useMemo(() => listSplitSessionIds(tree), [tree])
  const [focusedId, setFocusedId] = React.useState<string>(() => leafIds[0] ?? "")

  React.useEffect(() => {
    if (leafIds.length > 0 && !leafIds.includes(focusedId)) {
      setFocusedId(leafIds[0]!)
    }
  }, [focusedId, leafIds])

  const updateTree = React.useCallback(
    (nextTree: SplitTreeNode | null, nextFocus?: string) => {
      const nextIds = listSplitSessionIds(nextTree)
      for (const id of nextIds) {
        if (!ownerOf(groupId, id)) bindTabOwner(groupId, id, tab.id)
      }
      const primary = nextIds[0]
      ctx.tabs.update(groupId, tab.id, {
        params: {
          ...tab.params,
          ...(primary ? { sessionId: primary } : {}),
          splitTree: nextTree && nextIds.length > 1 ? nextTree : undefined,
        },
      })
      if (nextFocus) setFocusedId(nextFocus)
    },
    [ctx.tabs, groupId, tab.id, tab.params]
  )

  const expectedMachine = normalizeMachine(record.machine ?? primarySession?.machine)
  const hostId = `tab:${tab.id}`
  React.useEffect(() => {
    if (!active || !tree) return
    return ctx.on(TERMINAL_EVENTS.splitInto, (ev) => {
      if (ev.hostId !== hostId) return
      const matchingIds = ev.addedSessionIds.filter((id) => {
        const candidate = service.get(id)
        return Boolean(candidate && normalizeMachine(candidate.machine) === expectedMachine)
      })
      if (matchingIds.length === 0) return
      const next = splitTreeAtLeaf(tree, ev.paneSessionId, matchingIds, ev.side)
      updateTree(next, matchingIds[0])
      // 拼进这个会话的标签 = 加进这个会话（只允许同机器终端归入会话）。
      for (const id of matchingIds) {
        const added = service.get(id)
        if (added && !added.conversationIds.includes(groupId)) {
          void service.updateConversations(id, { add: [groupId] }).catch(() => {})
        }
      }
    })
  }, [active, ctx, expectedMachine, groupId, hostId, service, tree, updateTree])

  const computedTitle = React.useMemo(() => {
    if (leafIds.length === 0) return undefined
    if (leafIds.length === 1) {
      const s = sessionsById.get(leafIds[0]!)
      return s ? terminalName(s) : undefined
    }
    return leafIds
      .map((id) => sessionsById.get(id))
      .filter((s): s is TerminalSession => Boolean(s))
      .map(terminalName)
      .join(" · ")
  }, [leafIds, sessionsById])

  React.useEffect(() => {
    if (computedTitle && tab.title !== computedTitle) {
      ctx.tabs.update(groupId, tab.id, { title: computedTitle })
    }
  }, [computedTitle, ctx.tabs, groupId, tab.id, tab.title])

  if (!primarySession || !tree) {
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <TabHeader>
          <TabHeaderTitle>{_t("title")}</TabHeaderTitle>
        </TabHeader>
        <PanelLoadingState label={_t("view.connecting")} className="flex-1" />
      </div>
    )
  }

  return (
    <div
      {...(active ? { [TERMINAL_HOST_DROP_ATTR]: hostId } : {})}
      className="flex min-h-0 min-w-0 flex-1 flex-col"
    >
      <TabSplitNodeView
        node={tree}
        root={tree}
        sessionsById={sessionsById}
        focusedId={focusedId || primarySession.id}
        tabActive={active}
        totalLeaves={leafIds.length}
        machine={record.machine}
        onFocusPane={setFocusedId}
        onRatioChange={(branchId, ratio) => updateTree(updateSplitBranchRatio(tree, branchId, ratio))}
        onCloseLeaf={(id) => {
          if (leafIds.length <= 1) {
            service.close(id)
            return
          }
          const next = removeSessionsFromTree(tree, new Set([id]))
          unbindTabOwner(groupId, id)
          updateTree(next)
          service.close(id)
        }}
        onDetachLeaf={(id) => {
          const next = removeSessionsFromTree(tree, new Set([id]))
          updateTree(next)
          detachTabSessions(tab.id, groupId, [id], ctx.tabs, service)
        }}
        onUnsplitAll={() => {
          const keep = focusedId && leafIds.includes(focusedId) ? focusedId : leafIds[0]!
          const detached = leafIds.filter((id) => id !== keep)
          updateTree({ kind: "leaf", sessionId: keep }, keep)
          detachTabSessions(tab.id, groupId, detached, ctx.tabs, service)
        }}
        onDuplicate={(s) => {
          const created = service.create(groupId, {
            cwd: s.cwd,
            command: s.command,
            shell: s.shell,
            machine: s.machine ?? record.machine,
            machineName: s.machineName,
          })
          const tabId = ctx.tabs.open(groupId, "terminal", { params: { sessionId: created.id } })
          if (tabId) bindTabOwner(groupId, created.id, tabId)
        }}
        onNewWithProfile={(opts?: TerminalCreateOptions) => {
          const created = service.create(groupId, {
            ...(record.machine ? { machine: record.machine } : {}),
            ...(opts ?? {}),
          })
          const tabId = ctx.tabs.open(groupId, "terminal", { params: { sessionId: created.id } })
          if (tabId) bindTabOwner(groupId, created.id, tabId)
        }}
        onReviewChanges={ctx.tabs.getKind("changes") ? () => ctx.tabs.open(groupId, "changes") : undefined}
      />
    </div>
  )
}
