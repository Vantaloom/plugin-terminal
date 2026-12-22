import * as React from "react"
import { CircleAlertIcon, Columns2Icon, PlusIcon, SquareTerminalIcon, XIcon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"
import { Seam, useWorkbench } from "@vantaloom/workbench-kernel"

import {
  type TerminalCreateOptions,
  type TerminalSession,
  useMachineShells,
} from "../sessions/api"
import { type NewTerminalMenuProps, TERMINAL_STATION_SEAMS } from "../station/extension-points"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { Menu, MENU_CONTENT_CLASS, MenuValue } from "@vantaloom/plugin-sdk/shared/menu"
import { TabHeaderButton } from "@vantaloom/plugin-sdk/shared/tab-header"
import type { SplitTreeNode } from "../split-tree"

import { NS } from "./i18n"
import { TerminalPane } from "./terminal-pane"

export interface TerminalProfileMenuProps extends NewTerminalMenuProps {
  /** 会话所在机器（传了就固定按该机器列终端类型，不再弹出跨机选择子菜单）。 */
  machine?: string
  /** 是否在某个确定会话的作用域内。 */
  scopedToConversation?: boolean
}

export function TerminalProfileMenuContent({
  open,
  machine,
  scopedToConversation = false,
}: TerminalProfileMenuProps) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const cleanMachine = machine && machine !== "local" ? machine : undefined
  const { shells, error, retry } = useMachineShells(cleanMachine ? { id: cleanMachine } : undefined)
  const hasSeam =
    !scopedToConversation &&
    !cleanMachine &&
    Boolean(ctx.ui.resolveSeam(TERMINAL_STATION_SEAMS.newMenu).Component)
  if (hasSeam) {
    return <Seam<NewTerminalMenuProps> id={TERMINAL_STATION_SEAMS.newMenu} props={{ open }} />
  }
  const targetOpts: TerminalCreateOptions = cleanMachine ? { machine: cleanMachine } : {}
  if (error) {
    return (
      <Hint label={error} side="right" sideOffset={8}>
        <DropdownMenuItem
          onSelect={(e) => {
            e.preventDefault()
            retry()
          }}
        >
          <CircleAlertIcon className="text-destructive" />
          <span className="min-w-0 flex-1 truncate">{_t("shells.failed")}</span>
          <MenuValue>{_t("action.retry")}</MenuValue>
        </DropdownMenuItem>
      </Hint>
    )
  }
  if (shells.length === 0) {
    return (
      <DropdownMenuItem onSelect={() => open(targetOpts)}>
        <SquareTerminalIcon />
        {_t("title")}
      </DropdownMenuItem>
    )
  }
  return (
    <>
      {shells.map((shell) => (
        <DropdownMenuItem key={shell.id} onSelect={() => open({ ...targetOpts, shell: shell.id })}>
          <SquareTerminalIcon />
          {shell.label}
        </DropdownMenuItem>
      ))}
    </>
  )
}

export function TabSplitNodeView({
  node,
  root,
  sessionsById,
  focusedId,
  tabActive,
  totalLeaves,
  machine,
  onFocusPane,
  onRatioChange,
  onCloseLeaf,
  onDetachLeaf,
  onUnsplitAll,
  onDuplicate,
  onNewWithProfile,
  onReviewChanges,
}: {
  node: SplitTreeNode
  root: SplitTreeNode
  sessionsById: ReadonlyMap<string, TerminalSession>
  focusedId: string
  tabActive: boolean
  totalLeaves: number
  machine?: string
  onFocusPane: (id: string) => void
  onRatioChange: (branchId: string, ratio: number) => void
  onCloseLeaf: (id: string) => void
  onDetachLeaf: (id: string) => void
  onUnsplitAll: () => void
  onDuplicate: (session: TerminalSession) => void
  onNewWithProfile: (opts?: TerminalCreateOptions) => void
  onReviewChanges?: () => void
}) {
  const _t = useT(NS)
  const boxRef = React.useRef<HTMLDivElement>(null)

  if (node.kind === "leaf") {
    const session = sessionsById.get(node.sessionId)
    if (!session) return null
    const isFocused = focusedId === session.id
    return (
      <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
        {totalLeaves > 1 && isFocused ? (
          <span aria-hidden className="pointer-events-none absolute inset-x-0 top-0 z-10 h-0.5 bg-info" />
        ) : null}
        <TerminalPane
          session={session}
          active={tabActive && isFocused}
          onFocus={() => !isFocused && onFocusPane(session.id)}
          onClose={() => onCloseLeaf(session.id)}
          onDuplicate={() => onDuplicate(session)}
          headerExtra={
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <TabHeaderButton label={_t("toolbar.newWithProfile")}>
                  <PlusIcon />
                </TabHeaderButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
                <TerminalProfileMenuContent
                  open={onNewWithProfile}
                  machine={machine}
                  scopedToConversation
                />
              </DropdownMenuContent>
            </DropdownMenu>
          }
          headerExtraOverflowMenu={
            <DropdownMenuSub>
              <Menu.SubTrigger icon={PlusIcon} label={_t("toolbar.newWithProfile")} />
              <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
                <TerminalProfileMenuContent
                  open={onNewWithProfile}
                  machine={machine}
                  scopedToConversation
                />
              </DropdownMenuSubContent>
            </DropdownMenuSub>
          }
          menuExtra={
            totalLeaves > 1 ? (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => onDetachLeaf(session.id)}>
                  <XIcon />
                  {_t("split.removePane")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={onUnsplitAll}>
                  <Columns2Icon />
                  {_t("split.unsplitAll")}
                </DropdownMenuItem>
              </>
            ) : null
          }
          onReviewChanges={onReviewChanges}
        />
      </div>
    )
  }

  const isRow = node.direction === "row"
  const startResize = (event: React.PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || !boxRef.current) return
    event.preventDefault()
    const handle = event.currentTarget
    handle.setPointerCapture(event.pointerId)
    const rect = boxRef.current.getBoundingClientRect()
    const span = Math.max(1, isRow ? rect.width : rect.height)
    const origin = isRow ? rect.left : rect.top
    let raf = 0
    const onMove = (ev: PointerEvent) => {
      cancelAnimationFrame(raf)
      raf = requestAnimationFrame(() => {
        const pos = isRow ? ev.clientX : ev.clientY
        onRatioChange(node.id, (pos - origin) / span)
      })
    }
    const onUp = (ev: PointerEvent) => {
      cancelAnimationFrame(raf)
      try {
        handle.releasePointerCapture(ev.pointerId)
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
      <div
        className="flex min-h-0 min-w-0 overflow-hidden"
        style={{ flex: `${firstPct} 1 0%` }}
      >
        <TabSplitNodeView
          node={node.first}
          root={root}
          sessionsById={sessionsById}
          focusedId={focusedId}
          tabActive={tabActive}
          totalLeaves={totalLeaves}
          machine={machine}
          onFocusPane={onFocusPane}
          onRatioChange={onRatioChange}
          onCloseLeaf={onCloseLeaf}
          onDetachLeaf={onDetachLeaf}
          onUnsplitAll={onUnsplitAll}
          onDuplicate={onDuplicate}
          onNewWithProfile={onNewWithProfile}
          onReviewChanges={onReviewChanges}
        />
      </div>
      <div
        role="separator"
        aria-orientation={isRow ? "vertical" : "horizontal"}
        aria-label={_t("split.resizeAria")}
        onPointerDown={startResize}
        onDoubleClick={() => onRatioChange(node.id, 0.5)}
        className={cn(
          "relative z-10 shrink-0 bg-border hover:bg-ring/60",
          isRow
            ? "w-px cursor-col-resize before:absolute before:inset-y-0 before:-left-1.5 before:w-3 before:content-['']"
            : "h-px cursor-row-resize before:absolute before:inset-x-0 before:-top-1.5 before:h-3 before:content-['']"
        )}
      />
      <div
        className="flex min-h-0 min-w-0 overflow-hidden"
        style={{ flex: `${secondPct} 1 0%` }}
      >
        <TabSplitNodeView
          node={node.second}
          root={root}
          sessionsById={sessionsById}
          focusedId={focusedId}
          tabActive={tabActive}
          totalLeaves={totalLeaves}
          machine={machine}
          onFocusPane={onFocusPane}
          onRatioChange={onRatioChange}
          onCloseLeaf={onCloseLeaf}
          onDetachLeaf={onDetachLeaf}
          onUnsplitAll={onUnsplitAll}
          onDuplicate={onDuplicate}
          onNewWithProfile={onNewWithProfile}
          onReviewChanges={onReviewChanges}
        />
      </div>
    </div>
  )
}
