// 一栏终端：标题条（状态点、名字、工作目录、字号、刷新渲染、粘贴、重新启动、「…」）+ 终端 + 结束后的那一条（重新拉起 / 关闭）。
// 照旧版终端页里的一栏（apps/vantaloom/features/terminal-station/station-pane.tsx）搬来；右侧标签页的终端标签与左轨「终端」的
// 主画布（分屏时每一栏）共用这一份——关闭、再开一个、看改动这几样由用的地方决定，标题条与「…」里还能各自多放东西。

import * as React from "react"
import {
  AArrowDownIcon,
  AArrowUpIcon,
  ClipboardPasteIcon,
  CopyIcon,
  MoreHorizontalIcon,
  PencilIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  XIcon,
} from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@vantaloom/ui/components/context-menu"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { Popover, PopoverAnchor, PopoverContent } from "@vantaloom/ui/components/popover"
import { toast } from "@vantaloom/ui/components/sonner"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { TERMINAL_PANE_DROP_ATTR } from "./extension-points"

import {
  isLive,
  statusLabel,
  type TerminalSession,
  terminalName,
  useTerminalSessions,
} from "../sessions/api"
import { MENU_CONTENT_CLASS } from "@vantaloom/plugin-sdk/shared/menu"
import { TabHeader, TabHeaderButton, TabHeaderTitle } from "@vantaloom/plugin-sdk/shared/tab-header"

import { TerminalMenuItems } from "./terminal-menu"
import { FONT_SIZE_MAX, FONT_SIZE_MIN, terminalBackground } from "./terminal-prefs"
import { useTerminalPrefs } from "./use-terminal-prefs"
import { TerminalView, type TerminalViewHandle } from "./terminal-view"
import { t, useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

/* -------------------------------------------------------------------------- */
/* 顶栏的名字（点「改名」时就地弹一个输入框）                                       */
/* -------------------------------------------------------------------------- */

function TerminalTitle({
  session,
  renaming,
  onRenamingChange,
}: {
  session: TerminalSession
  renaming: boolean
  onRenamingChange: (open: boolean) => void
}) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const name = terminalName(session)
  const [draft, setDraft] = React.useState(name)
  const inputRef = React.useRef<HTMLInputElement>(null)
  const cancelRef = React.useRef(false)
  React.useEffect(() => {
    if (renaming) {
      setDraft(session.name ?? "")
      cancelRef.current = false
    }
  }, [renaming, session.name])
  const commit = () => {
    if (!cancelRef.current && draft.trim() !== (session.name ?? "")) service.rename(session.id, draft)
    onRenamingChange(false)
  }
  const live = isLive(session.status)
  return (
    <Popover open={renaming} onOpenChange={(open) => (open ? onRenamingChange(true) : commit())}>
      <PopoverAnchor asChild>
        <span className="flex min-w-0 shrink">
          <TabHeaderTitle
            title={`${name}（${statusLabel(session.status)}）`}
            icon={
              <span
                aria-hidden
                className={cn("size-1.5 shrink-0 rounded-full", live ? "bg-success" : "border border-muted-foreground/50")}
              />
            }
          >
            {name}
          </TabHeaderTitle>
        </span>
      </PopoverAnchor>
      <PopoverContent
        align="start"
        sideOffset={6}
        className="w-72 p-1"
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          inputRef.current?.focus()
          inputRef.current?.select()
        }}
        onEscapeKeyDown={() => {
          cancelRef.current = true
        }}
      >
        <label className="flex h-8 items-center gap-2 rounded-md px-2">
          <PencilIcon className="size-4 shrink-0 text-muted-foreground" />
          <input
            ref={inputRef}
            value={draft}
            placeholder={session.autoName}
            aria-label={_t("input.terminalName")}
            onChange={(event) => setDraft(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault()
                commit()
              }
            }}
            className="min-w-0 flex-1 bg-transparent text-body text-foreground outline-none select-text placeholder:text-muted-foreground"
          />
        </label>
      </PopoverContent>
    </Popover>
  )
}

async function readClipboardText(): Promise<string> {
  try {
    return await navigator.clipboard.readText()
  } catch {
    toast.error(t(NS, "clipboard.denied"))
    return ""
  }
}

export interface TerminalPaneProps {
  session: TerminalSession
  /** 这一栏是当前的（键盘焦点、光标闪）。 */
  active: boolean
  /** 关闭（标签页：关掉这张标签；终端页：结束这个终端）。 */
  onClose: () => void
  /** 再开一个同样的（同目录、同命令）。 */
  onDuplicate: () => void
  /** 「看这个终端改了什么」（有「改动」标签时才给）。 */
  onReviewChanges?: () => void
  /** 标题条「…」前面多放的按钮（终端页的分屏）。 */
  headerExtra?: React.ReactNode
  /** 超窄分屏下当 headerExtra 也被收进「…」菜单时的替代菜单项。 */
  headerExtraOverflowMenu?: React.ReactNode
  /** 「…」菜单末尾多放的项（终端页的分屏挪动）。 */
  menuExtra?: React.ReactNode
  /** 指针在这一栏里按下（分屏时据此换当前栏）。 */
  onFocus?: () => void
  className?: string
}

export function TerminalPane({
  session,
  active,
  onClose,
  onDuplicate,
  onReviewChanges,
  headerExtra,
  headerExtraOverflowMenu,
  menuExtra,
  onFocus,
  className,
}: TerminalPaneProps) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const [prefs, updateTerminalPrefs] = useTerminalPrefs()
  const viewRef = React.useRef<TerminalViewHandle>(null)
  const paneRef = React.useRef<HTMLDivElement>(null)
  const [renaming, setRenaming] = React.useState(false)
  const [headerWidth, setHeaderWidth] = React.useState(520)

  React.useLayoutEffect(() => {
    const el = paneRef.current
    if (!el || typeof ResizeObserver === "undefined") return
    const sync = () => {
      const w = el.getBoundingClientRect().width
      if (w > 0) setHeaderWidth(Math.round(w))
    }
    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const live = isLive(session.status)
  const background = terminalBackground(prefs.background)
  const restart = () => {
    service.restart(session.id)
    window.setTimeout(() => viewRef.current?.focus(), 0)
  }

  // 自适应顶栏分级压缩：
  //   1) 先隐藏行内工作目录并持续压缩标题（truncate）；
  //   2) 宽度 < 340px：把 A↓ / A↑ / 刷新渲染 收进「…」菜单；
  //   3) 宽度 < 248px：再把 粘贴 / 重新启动 收进「…」菜单；
  //   4) 宽度 < 184px（如有替代菜单项）：连附加按钮也收进「…」，确保顶栏永远完整显示不溢出！
  const showInlineCwd = headerWidth >= 420
  const showInlineMachine = headerWidth >= 300
  const foldFontAndRefresh = headerWidth < 340
  const foldPasteAndRestart = headerWidth < 248
  const foldHeaderExtra = headerWidth < 184 && Boolean(headerExtraOverflowMenu)

  return (
    <div
      ref={paneRef}
      {...{ [TERMINAL_PANE_DROP_ATTR]: session.id }}
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col", className)}
      onPointerDownCapture={onFocus}
    >
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <TabHeader className="min-w-0 overflow-hidden">
            <div className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
              <TerminalTitle session={session} renaming={renaming} onRenamingChange={setRenaming} />
              {session.machineName && showInlineMachine ? (
                <span className="shrink-0 rounded-sm bg-foreground/[0.06] px-1.5 py-0.5 text-micro text-muted-foreground">
                  {session.machineName}
                </span>
              ) : null}
              {showInlineCwd ? (
                <Hint label={session.cwd} side="bottom">
                  <span className="min-w-0 truncate font-mono text-label text-muted-foreground">
                    {session.cwd}
                  </span>
                </Hint>
              ) : null}
            </div>
            <div className="flex shrink-0 items-center gap-0.5">
              {!foldFontAndRefresh ? (
                <>
                  <TabHeaderButton
                    label={_t("toolbar.fontDecrease")}
                    disabled={prefs.fontSize <= FONT_SIZE_MIN}
                    onClick={() => updateTerminalPrefs({ fontSize: prefs.fontSize - 1 })}
                  >
                    <AArrowDownIcon />
                  </TabHeaderButton>
                  <TabHeaderButton
                    label={_t("toolbar.fontIncrease")}
                    disabled={prefs.fontSize >= FONT_SIZE_MAX}
                    onClick={() => updateTerminalPrefs({ fontSize: prefs.fontSize + 1 })}
                  >
                    <AArrowUpIcon />
                  </TabHeaderButton>
                  <TabHeaderButton
                    label={_t("toolbar.refreshHint")}
                    onClick={() => viewRef.current?.repaint()}
                  >
                    <RefreshCwIcon />
                  </TabHeaderButton>
                </>
              ) : null}
              {!foldPasteAndRestart ? (
                <>
                  <TabHeaderButton
                    label={_t("toolbar.paste")}
                    disabled={!live}
                    onClick={() => void readClipboardText().then((text) => viewRef.current?.paste(text))}
                  >
                    <ClipboardPasteIcon />
                  </TabHeaderButton>
                  <TabHeaderButton label={live ? _t("toolbar.restart") : _t("toolbar.relaunch")} onClick={restart}>
                    <RotateCcwIcon />
                  </TabHeaderButton>
                </>
              ) : null}
              {!foldHeaderExtra ? headerExtra : null}
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <TabHeaderButton label={_t("toolbar.more")}>
                    <MoreHorizontalIcon />
                  </TabHeaderButton>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
                  {foldFontAndRefresh || foldPasteAndRestart || foldHeaderExtra ? (
                    <>
                      {foldPasteAndRestart ? (
                        <>
                          <DropdownMenuItem
                            disabled={!live}
                            onSelect={() => void readClipboardText().then((text) => viewRef.current?.paste(text))}
                          >
                            <ClipboardPasteIcon />
                            {_t("toolbar.paste")}
                          </DropdownMenuItem>
                          <DropdownMenuItem onSelect={restart}>
                            <RotateCcwIcon />
                            {live ? _t("toolbar.restart") : _t("toolbar.relaunch")}
                          </DropdownMenuItem>
                        </>
                      ) : null}
                      {foldFontAndRefresh ? (
                        <>
                          <DropdownMenuItem
                            disabled={prefs.fontSize <= FONT_SIZE_MIN}
                            onSelect={(ev) => {
                              ev.preventDefault()
                              if (prefs.fontSize > FONT_SIZE_MIN) {
                                updateTerminalPrefs({ fontSize: prefs.fontSize - 1 })
                              }
                            }}
                          >
                            <AArrowDownIcon />
                            {_t("toolbar.fontDecrease")}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={prefs.fontSize >= FONT_SIZE_MAX}
                            onSelect={(ev) => {
                              ev.preventDefault()
                              if (prefs.fontSize < FONT_SIZE_MAX) {
                                updateTerminalPrefs({ fontSize: prefs.fontSize + 1 })
                              }
                            }}
                          >
                            <AArrowUpIcon />
                            {_t("toolbar.fontIncrease")}
                          </DropdownMenuItem>
                          <DropdownMenuItem onSelect={() => viewRef.current?.repaint()}>
                            <RefreshCwIcon />
                            {_t("toolbar.refresh")}
                          </DropdownMenuItem>
                        </>
                      ) : null}
                      {foldHeaderExtra ? headerExtraOverflowMenu : null}
                      <DropdownMenuSeparator />
                    </>
                  ) : null}
                  <TerminalMenuItems
                    session={session}
                    prefs={prefs}
                    actions={{
                      rename: () => window.setTimeout(() => setRenaming(true), 0),
                      resetName: () => service.rename(session.id, ""),
                      duplicate: onDuplicate,
                      reviewChanges: onReviewChanges,
                      copy: (text, what) =>
                        void copyTextToClipboard(text).then((ok) =>
                          ok ? toast(_t("copy.copiedWhat", { what })) : toast.error(_t("copy.failed"))
                        ),
                      close: onClose,
                    }}
                  />
                  {menuExtra}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </TabHeader>
        </ContextMenuTrigger>
        <ContextMenuContent menuTarget={{ kind: "terminal.pane", id: session.id }} className="min-w-44">
          <ContextMenuItem onSelect={() => window.setTimeout(() => setRenaming(true), 0)}>
            <PencilIcon />
            {_t("action.rename")}</ContextMenuItem>
          <ContextMenuItem
            disabled={!live}
            onSelect={() => void readClipboardText().then((text) => viewRef.current?.paste(text))}
          >
            <ClipboardPasteIcon />
            {_t("toolbar.paste")}</ContextMenuItem>
          <ContextMenuItem onSelect={() => viewRef.current?.repaint()}>
            <RefreshCwIcon />
            {_t("toolbar.refresh")}</ContextMenuItem>
          <ContextMenuItem
            onSelect={() =>
              void copyTextToClipboard(session.cwd).then((ok) => (ok ? toast(_t("copy.copiedCwd")) : toast.error(_t("copy.failed"))))
            }
          >
            <CopyIcon />
            {_t("copy.cwd")}</ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem onSelect={restart}>
            <RotateCcwIcon />
            {live ? _t("toolbar.restart") : _t("toolbar.relaunch")}
          </ContextMenuItem>
          <ContextMenuItem variant="destructive" onSelect={onClose}>
            <XIcon />
            {_t("action.closeTerminal")}</ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
      <div
        className="min-h-0 flex-1 pt-1 pl-1"
        style={background.background ? { background: background.background } : undefined}
      >
        <TerminalView
          key={`${session.id}:${session.generation}`}
          ref={viewRef}
          session={session}
          prefs={prefs}
          active={active}
        />
      </div>
      {live ? null : (
        <div className="flex shrink-0 flex-wrap items-center justify-center gap-2 border-t border-border px-3 py-1.5 text-label">
          <span className="text-muted-foreground">
            {statusLabel(session.status)}
            {session.exitCode ? _t("exitCode.paren", { code: session.exitCode }) : ""}
          </span>
          <Button size="xs" onClick={restart}>
            <RotateCcwIcon /> {_t("toolbar.relaunch")}
          </Button>
          <Button size="xs" variant="ghost" onClick={onClose}>
            {_t("toolbar.close")}</Button>
        </div>
      )}
    </div>
  )
}
