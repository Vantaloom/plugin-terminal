// 终端工作台主画布（/terminals/<终端>）：支持任意二维递归分屏树（左右并排 + 上下叠排）、拖拽终端动态显示圆角/方角匹配的分屏落区、
// 指针抓取平滑拖拽分隔线，以及超窄分屏下的顶栏自适应按钮收纳。

import * as React from "react"
import { ArrowLeftIcon, ArrowRightIcon, Columns2Icon, SquareTerminalIcon, XIcon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { TerminalPane } from "../tab/api"
import { TERMINAL_EVENTS, TERMINAL_HOST_DROP_ATTR } from "../tab/extension-points"
import { type TerminalSession, terminalName, useTerminalSessions } from "../sessions/api"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { Menu, MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { TabHeaderButton } from "@vantaloom/plugin-sdk/shared/tab-header"
import type { SplitTreeNode } from "../split-tree"

import { NS } from "./i18n"
import { NewTerminalSub } from "./new-menu"
import {
  addToSplit,
  cancelSplit,
  leaveSplit,
  moveInSplit,
  setSplitBranchRatio,
  SPLIT_MAX,
  splitWithSessions,
  type TerminalSplit,
  useSplits,
} from "./store"
import { terminalIdOf, terminalRoute, useOpenTerminal, useTerminals } from "./terminals"

export function TerminalStage({ route }: { route: string }) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const service = useTerminalSessions()
  const terminals = useTerminals()
  const splits = useSplits()
  const openTerminal = useOpenTerminal()
  const currentId = terminalIdOf(route) ?? ""
  const split = splits.find((item) => item.members.includes(currentId))

  const sessionsById = React.useMemo(
    () => new Map(terminals.map((s) => [s.id, s])),
    [terminals]
  )
  const members = React.useMemo(
    () =>
      (split ? split.members : [currentId])
        .map((id) => sessionsById.get(id))
        .filter((s): s is TerminalSession => Boolean(s)),
    [currentId, sessionsById, split]
  )

  const go = React.useCallback(
    (id: string) => ctx.shell.navigate(terminalRoute(id)),
    [ctx.shell]
  )

  // 监听终端主画布的分屏拖拽投递事件：把侧边栏终端（或分屏组）拖到任意窗格上即可按左/右/上/下方位创建自定义分屏
  React.useEffect(
    () =>
      ctx.on(TERMINAL_EVENTS.splitInto, (ev) => {
        if (ev.hostId !== "stage") return
        splitWithSessions(ev.paneSessionId, ev.addedSessionIds, ev.side)
        if (ev.addedSessionIds[0]) go(ev.addedSessionIds[0])
      }),
    [ctx, go]
  )

  const close = (id: string) => {
    const siblings = members.filter((session) => session.id !== id)
    leaveSplit(id)
    service.close(id)
    if (id !== currentId) return
    const next = siblings[0] ?? service.list().filter((session) => session.id !== id).at(-1)
    ctx.shell.navigate(next ? terminalRoute(next.id) : "/factory/overview")
  }

  if (members.length === 0) {
    return (
      <EmptyState
        description={_t("state.exitedHint")}
        className="vtl-view-fade-in"
      />
    )
  }

  const rootTree: SplitTreeNode = split
    ? split.root
    : { kind: "leaf", sessionId: members[0]!.id }

  return (
    <div
      {...{ [TERMINAL_HOST_DROP_ATTR]: "stage" }}
      className="vtl-view-fade-in flex min-h-0 min-w-0 flex-1"
    >
      <StageSplitTreeView
        node={rootTree}
        split={split}
        members={members}
        sessionsById={sessionsById}
        currentId={currentId}
        onOpen={go}
        onClose={close}
        onDuplicate={(session) => openTerminal({ cwd: session.cwd, command: session.command })}
      />
    </div>
  )
}

function StageSplitTreeView({
  node,
  split,
  members,
  sessionsById,
  currentId,
  onOpen,
  onClose,
  onDuplicate,
}: {
  node: SplitTreeNode
  split: TerminalSplit | undefined
  members: readonly TerminalSession[]
  sessionsById: ReadonlyMap<string, TerminalSession>
  currentId: string
  onOpen: (id: string) => void
  onClose: (id: string) => void
  onDuplicate: (session: TerminalSession) => void
}) {
  const _t = useT(NS)
  const boxRef = React.useRef<HTMLDivElement>(null)

  if (node.kind === "leaf") {
    const session = sessionsById.get(node.sessionId)
    if (!session) return null
    const current = session.id === currentId
    const idx = members.findIndex((m) => m.id === session.id)
    return (
      <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
        {members.length > 1 && current ? (
          <span aria-hidden className="pointer-events-none absolute inset-x-0 top-0 z-10 h-0.5 bg-info" />
        ) : null}
        <TerminalPane
          session={session}
          active={current}
          onFocus={() => !current && onOpen(session.id)}
          onClose={() => onClose(session.id)}
          onDuplicate={() => onDuplicate(session)}
          headerExtra={<SplitButton session={session} split={split} onOpen={onOpen} />}
          headerExtraOverflowMenu={<SplitOverflowSubmenu session={session} split={split} onOpen={onOpen} />}
          menuExtra={
            split ? (
              <SplitMenuItems
                session={session}
                split={split}
                first={idx === 0}
                last={idx === members.length - 1}
              />
            ) : null
          }
        />
      </div>
    )
  }

  const isRow = node.direction === "row"
  const startResize = (event: React.PointerEvent<HTMLDivElement>) => {
    if (!split || !boxRef.current || event.button !== 0) return
    event.preventDefault()
    const handle = event.currentTarget
    handle.setPointerCapture(event.pointerId)
    const rect = boxRef.current.getBoundingClientRect()
    const span = Math.max(1, isRow ? rect.width : rect.height)
    const origin = isRow ? rect.left : rect.top
    let frame = 0
    const onMove = (move: PointerEvent) => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const pos = isRow ? move.clientX : move.clientY
        setSplitBranchRatio(split.id, node.id, (pos - origin) / span)
      })
    }
    const onUp = (up: PointerEvent) => {
      cancelAnimationFrame(frame)
      try {
        handle.releasePointerCapture(up.pointerId)
      } catch {}
      handle.removeEventListener("pointermove", onMove)
      handle.removeEventListener("pointerup", onUp)
      handle.removeEventListener("pointercancel", onUp)
    }
    handle.addEventListener("pointermove", onMove)
    handle.addEventListener("pointerup", onUp)
    handle.addEventListener("pointercancel", onUp)
  }

  const firstPct = node.ratio * 100
  const secondPct = (1 - node.ratio) * 100

  return (
    <div
      ref={boxRef}
      className={cn(
        "flex min-h-0 min-w-0 flex-1",
        isRow ? "flex-row" : "flex-col"
      )}
    >
      <div className="flex min-h-0 min-w-0 overflow-hidden" style={{ flex: `${firstPct} 1 0%` }}>
        <StageSplitTreeView
          node={node.first}
          split={split}
          members={members}
          sessionsById={sessionsById}
          currentId={currentId}
          onOpen={onOpen}
          onClose={onClose}
          onDuplicate={onDuplicate}
        />
      </div>
      <div
        role="separator"
        aria-orientation={isRow ? "vertical" : "horizontal"}
        aria-label={_t("split.resizeAria")}
        onPointerDown={startResize}
        onDoubleClick={() => split && setSplitBranchRatio(split.id, node.id, 0.5)}
        className={cn(
          "relative z-10 shrink-0 bg-border hover:bg-ring/60",
          isRow
            ? "w-px cursor-col-resize before:absolute before:inset-y-0 before:-left-1.5 before:w-3 before:content-['']"
            : "h-px cursor-row-resize before:absolute before:inset-x-0 before:-top-1.5 before:h-3 before:content-['']"
        )}
      />
      <div className="flex min-h-0 min-w-0 overflow-hidden" style={{ flex: `${secondPct} 1 0%` }}>
        <StageSplitTreeView
          node={node.second}
          split={split}
          members={members}
          sessionsById={sessionsById}
          currentId={currentId}
          onOpen={onOpen}
          onClose={onClose}
          onDuplicate={onDuplicate}
        />
      </div>
    </div>
  )
}

function SplitMenuChoices({
  session,
  split,
  onOpen,
}: {
  session: TerminalSession
  split: TerminalSplit | undefined
  onOpen: (id: string) => void
}) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const terminals = useTerminals()
  const others = terminals.filter((item) => !(split ?? { members: [session.id] }).members.includes(item.id))
  return (
    <>
      <NewTerminalSub
        open={(options) => {
          const created = service.create("", options)
          addToSplit(session.id, created.id, "right")
          onOpen(created.id)
        }}
      />
      {others.length > 0 ? (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuLabel>{_t("split.existing")}</DropdownMenuLabel>
          {others.map((item) => (
            <DropdownMenuItem
              key={item.id}
              onSelect={() => {
                addToSplit(session.id, item.id, "right")
                onOpen(item.id)
              }}
            >
              <SquareTerminalIcon />
              <span className="min-w-0 flex-1 truncate">{terminalName(item)}</span>
            </DropdownMenuItem>
          ))}
        </>
      ) : null}
    </>
  )
}

function SplitButton({
  session,
  split,
  onOpen,
}: {
  session: TerminalSession
  split: TerminalSplit | undefined
  onOpen: (id: string) => void
}) {
  const _t = useT(NS)
  const full = (split?.members.length ?? 1) >= SPLIT_MAX
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <TabHeaderButton label={full ? _t("split.limitHint", { max: SPLIT_MAX }) : _t("split.label")} disabled={full}>
          <Columns2Icon />
        </TabHeaderButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        <SplitMenuChoices session={session} split={split} onOpen={onOpen} />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function SplitOverflowSubmenu({
  session,
  split,
  onOpen,
}: {
  session: TerminalSession
  split: TerminalSplit | undefined
  onOpen: (id: string) => void
}) {
  const _t = useT(NS)
  const full = (split?.members.length ?? 1) >= SPLIT_MAX
  return (
    <DropdownMenuSub>
      <Menu.SubTrigger icon={Columns2Icon} label={_t("split.label")} disabled={full} />
      {!full ? (
        <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
          <SplitMenuChoices session={session} split={split} onOpen={onOpen} />
        </DropdownMenuSubContent>
      ) : null}
    </DropdownMenuSub>
  )
}

function SplitMenuItems({
  session,
  split,
  first,
  last,
}: {
  session: TerminalSession
  split: TerminalSplit
  first: boolean
  last: boolean
}) {
  const _t = useT(NS)
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuItem disabled={first} onSelect={() => moveInSplit(session.id, -1)}>
        <ArrowLeftIcon />
        {_t("split.moveLeft")}
      </DropdownMenuItem>
      <DropdownMenuItem disabled={last} onSelect={() => moveInSplit(session.id, 1)}>
        <ArrowRightIcon />
        {_t("split.moveRight")}
      </DropdownMenuItem>
      <DropdownMenuItem onSelect={() => leaveSplit(session.id)}>
        <XIcon />
        {_t("split.remove")}
      </DropdownMenuItem>
      <DropdownMenuItem onSelect={() => cancelSplit(split.id)}>
        <Columns2Icon />
        {_t("split.unsplit")}
      </DropdownMenuItem>
    </>
  )
}
