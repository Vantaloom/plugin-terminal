import * as React from "react"
import {
  Columns2Icon,
  CopyIcon,
  FolderIcon,
  MessageSquareIcon,
  MessagesSquareIcon,
  MonitorIcon,
  RotateCcwIcon,
  SquareTerminalIcon,
  Trash2Icon,
} from "lucide-react"

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import { MarqueeText } from "@vantaloom/ui/components/marquee-text"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"

import {
  asFolderTreeDrop,
  FOLDER_TREE_DRAG_ATTRS,
  useDragClickGuard,
  useLongPressDrag,
  useWorkbenchDragSnapshot,
  type WorkbenchDragPayload,
} from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import { useFlyoutRetain, type ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { isLive, type TerminalSession, terminalName, useTerminalSessions } from "../sessions/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"

import { NS } from "./i18n"
import { baseName } from "./tree-filters"

export function TerminalRow({
  session,
  conversations,
  onShowConversations,
  active,
  appearance,
  section,
  folderId,
  onOpen,
  buildDragPayload,
}: {
  session: TerminalSession
  /** 所属会话的名字（L62；空 = 用户终端）。 */
  conversations: readonly string[]
  /** 右键「终端所属会话」。 */
  onShowConversations: () => void
  active: boolean
  appearance: ViewState["appearance"]
  section: string
  folderId: string
  onOpen: () => void
  buildDragPayload: () => WorkbenchDragPayload
}) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const retain = useFlyoutRetain()
  const dragSnap = useWorkbenchDragSnapshot()
  const shouldSuppressClick = useDragClickGuard()
  const isBeingDragged =
    dragSnap.active &&
    dragSnap.item?.sidebarScope === "terminals" &&
    dragSnap.item?.id === session.id
  const btnRef = React.useRef<HTMLButtonElement>(null)
  const handlePointerDown = useLongPressDrag({
    getRowElement: () => btnRef.current,
    buildPayload: buildDragPayload,
  })
  const live = isLive(session.status)
  const name = terminalName(session)
  const conversation = conversations[0]
  const moreConversations = conversations.length - 1

  return (
    <ContextMenu onOpenChange={retain}>
      <Hint label={[name, conversations.join(", "), session.machineName, session.cwd].filter(Boolean).join(" · ")} side="right">
        <ContextMenuTrigger asChild>
          <button
            ref={btnRef}
            type="button"
            onPointerDown={handlePointerDown}
            onClick={(event) => {
              if (shouldSuppressClick()) {
                event.preventDefault()
                return
              }
              onOpen()
            }}
            aria-current={active ? "page" : undefined}
            {...{
              [FOLDER_TREE_DRAG_ATTRS.rowId]: session.id,
              [FOLDER_TREE_DRAG_ATTRS.rowKind]: "item",
              [FOLDER_TREE_DRAG_ATTRS.rowSection]: section,
              [FOLDER_TREE_DRAG_ATTRS.rowFolder]: folderId,
            }}
            className={cn(
              "group flex w-full min-w-0 items-center gap-3 rounded-lg px-3 py-1 text-left text-body transition-[background-color,color,opacity] duration-150 data-[state=open]:bg-muted data-[state=open]:text-foreground",
              isBeingDragged && "opacity-35",
              active
                ? "bg-muted text-foreground"
                : live
                  ? "text-foreground/80 hover:bg-muted hover:text-foreground"
                  : "text-muted-foreground hover:bg-muted hover:text-foreground"
            )}
          >
            <span
              aria-label={live ? _t("state.running") : _t("state.exited")}
              className={cn("size-1.5 shrink-0 rounded-full", live ? "bg-success" : "border border-muted-foreground/60")}
            />
            <MarqueeText className="flex-1">{name}</MarqueeText>
            {session.machineName ? (
              <span className="flex max-w-24 shrink-0 items-center gap-1 text-micro leading-none text-muted-foreground/70">
                <MonitorIcon className="size-3 shrink-0" />
                <span className="truncate">{session.machineName}</span>
              </span>
            ) : null}
            {conversation && appearance.conversation ? (
              <span className="flex max-w-24 shrink-0 items-center gap-1 text-micro leading-none text-muted-foreground/70">
                <MessageSquareIcon className="size-3 shrink-0" />
                <span className="truncate">{conversation}</span>
                {moreConversations > 0 ? (
                  <span className="shrink-0 tabular-nums">{_t("row.moreConversations", { n: moreConversations })}</span>
                ) : null}
              </span>
            ) : null}
            {appearance.cwd ? (
              <span className="max-w-24 shrink-0 truncate font-mono text-micro leading-none text-muted-foreground/60">
                {baseName(session.cwd)}
              </span>
            ) : null}
          </button>
        </ContextMenuTrigger>
      </Hint>
      <ContextMenuContent menuTarget={{ kind: "terminal.session", id: session.id, scope: folderId }} className={MENU_CONTENT_CLASS}>
        <ContextMenuItem onSelect={onOpen}>
          <SquareTerminalIcon />
          {_t("action.openTerminal")}
        </ContextMenuItem>
        <ContextMenuItem onSelect={() => service.restart(session.id)}>
          <RotateCcwIcon />
          {live ? _t("action.restart") : _t("action.relaunch")}
        </ContextMenuItem>
        <ContextMenuItem onSelect={onShowConversations}>
          <MessagesSquareIcon />
          {_t("action.terminalConversations")}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem
          onSelect={() =>
            void copyTextToClipboard(name)
              .then((ok) => (ok ? toast(_t("toast.copiedName")) : toast.error(_t("toast.copyFailed"))))
              .catch(() => toast.error(_t("toast.copyFailed")))
          }
        >
          <CopyIcon />
          {_t("action.copyName")}
        </ContextMenuItem>
        <ContextMenuItem
          onSelect={() =>
            void copyTextToClipboard(session.cwd)
              .then((ok) => (ok ? toast(_t("toast.copiedCwd")) : toast.error(_t("toast.copyFailed"))))
              .catch(() => toast.error(_t("toast.copyFailed")))
          }
        >
          <FolderIcon />
          {_t("action.copyCwd")}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem variant="destructive" onSelect={() => service.close(session.id)}>
          <Trash2Icon />
          {_t("action.closeTerminal")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}

export function SplitRow({
  splitId,
  names,
  count,
  open,
  section,
  folderId,
  onToggle,
  onUnsplit,
  buildDragPayload,
}: {
  splitId: string
  names: string
  count: number
  open: boolean
  section: string
  folderId: string
  onToggle: () => void
  onUnsplit: () => void
  buildDragPayload: () => WorkbenchDragPayload
}) {
  const _t = useT(NS)
  const retain = useFlyoutRetain()
  const dragSnap = useWorkbenchDragSnapshot()
  const shouldSuppressClick = useDragClickGuard()
  const splitKey = `split:${splitId}`
  const folderDrop = dragSnap.active ? asFolderTreeDrop(dragSnap.hit, "terminals") : null
  const isMagnetTarget =
    folderDrop?.kind === "folder" && folderDrop.folderId === splitKey
  const isBeingDragged =
    dragSnap.active &&
    dragSnap.item?.sidebarScope === "terminals" &&
    dragSnap.item?.id === splitKey
  const btnRef = React.useRef<HTMLButtonElement>(null)
  const onToggleRef = React.useRef(onToggle)
  onToggleRef.current = onToggle

  React.useEffect(() => {
    if (!isMagnetTarget || open) return
    const timer = window.setTimeout(() => onToggleRef.current(), 460)
    return () => window.clearTimeout(timer)
  }, [isMagnetTarget, open])

  const handlePointerDown = useLongPressDrag({
    getRowElement: () => btnRef.current,
    buildPayload: buildDragPayload,
  })

  return (
    <ContextMenu onOpenChange={retain}>
      <Hint label={_t("split.title", { names })} side="right">
        <ContextMenuTrigger asChild>
          <button
            ref={btnRef}
            type="button"
            onPointerDown={handlePointerDown}
            onClick={(event) => {
              if (shouldSuppressClick()) {
                event.preventDefault()
                return
              }
              onToggle()
            }}
            aria-expanded={open}
            {...{
              [FOLDER_TREE_DRAG_ATTRS.folderHeader]: splitKey,
              [FOLDER_TREE_DRAG_ATTRS.folderName]: names,
              [FOLDER_TREE_DRAG_ATTRS.rowId]: splitKey,
              [FOLDER_TREE_DRAG_ATTRS.rowKind]: "item",
              [FOLDER_TREE_DRAG_ATTRS.rowSection]: section,
              [FOLDER_TREE_DRAG_ATTRS.rowFolder]: folderId,
            }}
            className={cn(
              "group flex w-full min-w-0 items-center gap-3 rounded-lg px-3 py-1 text-left text-body transition-[background-color,color,opacity] duration-150",
              isBeingDragged && "opacity-35",
              isMagnetTarget
                ? "text-foreground"
                : "text-foreground/80 hover:bg-muted hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground"
            )}
          >
            <Columns2Icon
              className={cn(
                "size-4 shrink-0 transition-colors",
                isMagnetTarget ? "text-info-ink" : "text-muted-foreground"
              )}
            />
            <MarqueeText className="flex-1">{names}</MarqueeText>
            <span
              className={cn(
                "shrink-0 text-micro leading-none tabular-nums",
                isMagnetTarget ? "font-medium text-info-ink" : "text-muted-foreground/60"
              )}
            >
              {count}
            </span>
          </button>
        </ContextMenuTrigger>
      </Hint>
      <ContextMenuContent menuTarget={{ kind: "terminal.split", id: splitId, scope: folderId }} className={MENU_CONTENT_CLASS}>
        <ContextMenuItem onSelect={onToggle}>
          <Columns2Icon />
          {open ? _t("split.collapse") : _t("split.expand")}
        </ContextMenuItem>
        <ContextMenuItem
          onSelect={() =>
            void copyTextToClipboard(names)
              .then((ok) => (ok ? toast(_t("toast.copiedName")) : toast.error(_t("toast.copyFailed"))))
              .catch(() => toast.error(_t("toast.copyFailed")))
          }
        >
          <CopyIcon />
          {_t("action.copyName")}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem onSelect={onUnsplit}>
          <Columns2Icon />
          {_t("split.unsplit")}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  )
}
