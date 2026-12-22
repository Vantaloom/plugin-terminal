// 一个终端：一块 xterm 接到终端会话服务上的一个会话。从旧版 apps/vantaloom/features/terminal-station/station-terminal.tsx
// 搬来，去掉了网络那一半（快照 / 续订 / 输入序号重发 / 重连 / 多屏尺寸协商——那些是服务的事，换真后端时由服务做）：
//   · 画面：先把服务给的屏幕画上，再接着收输出（挂上之前到的先攒着，xterm 就绪时一起写）；
//   · 输入：xterm 收到的键原样交给服务；尺寸变了告诉服务；
//   · 外观：字号 / 行距 / 光标 / 回滚 / 滚轮 / 背景跟着偏好走，背景换了按共享组件同一套规则重算主题；
//   · 复制粘贴键对齐 Windows Terminal、OSC 52 剪贴板、选中即复制；
//   · 拖进 / 粘贴进文件：先存到跑终端的机器上，再把带引号的完整路径敲进去。

import * as React from "react"

import {
  createTerminalTheme,
  TerminalTabSurface,
  type TerminalTabSurfaceApi,
} from "../terminal-tab-group"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"
import { cn } from "@vantaloom/ui/lib/utils"

import { type TerminalSession, useTerminalSessions } from "../sessions/api"

import { setupOsc52Clipboard } from "./osc52-clipboard"
import { installTerminalKeys } from "./terminal-keys"
import { terminalBackground, type TerminalPrefs } from "./terminal-prefs"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { PanelLoadingState } from "@vantaloom/plugin-sdk/shared/loading-state"
import { NS } from "./i18n"

export type TerminalViewHandle = {
  /** 往终端里发一段字节。 */
  send: (data: string) => void
  /** 粘贴一段文字（走终端的粘贴通道：程序开了括号粘贴模式时会包起来）。 */
  paste: (text: string) => void
  focus: () => void
  /** 刷新渲染：清掉本地画面，重新取一次服务端的屏幕。 */
  repaint: () => void
}

/** 拖进来的是不是文件。 */
function draggingFiles(transfer: DataTransfer | null): boolean {
  return Boolean(transfer && Array.from(transfer.types).includes("Files"))
}

/** 拖进 / 粘贴文件那一下的状态（显示在终端底部）。 */
type FileTransfer = { phase: "hover" } | { phase: "uploading"; label: string } | { phase: "error"; message: string }

/** 剪贴板里的截图都叫 image.png：给它一个看得出来源和时间的名字。 */
function pastedFileName(file: { name: string; type: string }, now: Date): string {
  const generic = !file.name || /^image\.(png|jpe?g|gif|webp|bmp)$/i.test(file.name)
  if (!generic) return file.name
  const ext = file.type.startsWith("image/")
    ? file.type.slice("image/".length).replace("jpeg", "jpg").replace(/[^a-z0-9]/gi, "") || "png"
    : "bin"
  const pad = (n: number) => String(n).padStart(2, "0")
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
  return `pasted-${stamp}.${ext}`
}

export const TerminalView = React.forwardRef<
  TerminalViewHandle,
  {
    session: TerminalSession
    prefs: TerminalPrefs
    /** 这个终端在前面：接键盘焦点。 */
    active: boolean
    className?: string
  }
>(function TerminalView({ session, prefs, active, className }, ref) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const id = session.id
  const wrapperRef = React.useRef<HTMLDivElement>(null)
  const apiRef = React.useRef<TerminalTabSurfaceApi | null>(null)
  const pendingRef = React.useRef("")
  const surfaceCleanupRef = React.useRef<(() => void) | null>(null)
  const prefsRef = React.useRef(prefs)
  prefsRef.current = prefs
  const [fileTransfer, setFileTransfer] = React.useState<FileTransfer | null>(null)
  const fileTransferTimerRef = React.useRef<number | undefined>(undefined)

  // 屏幕 + 输出流：挂上就订（xterm 是异步建的，就绪前到的先攒着）。组件按「会话 + 第几次拉起」重挂。
  React.useEffect(() => {
    pendingRef.current = service.screen(id)
    const off = service.onOutput(id, (data) => {
      const api = apiRef.current
      if (api) api.write(data)
      else pendingRef.current += data
    })
    return () => {
      off()
      surfaceCleanupRef.current?.()
      surfaceCleanupRef.current = null
    }
  }, [service, id])

  const applyAppearance = React.useCallback(() => {
    const api = apiRef.current
    const wrapper = wrapperRef.current
    if (!api || !wrapper) return
    const current = prefsRef.current
    const terminal = api.terminal
    let layoutChanged = false
    if (terminal.options.fontSize !== current.fontSize) {
      terminal.options.fontSize = current.fontSize
      layoutChanged = true
    }
    if (terminal.options.lineHeight !== current.lineHeight) {
      terminal.options.lineHeight = current.lineHeight
      layoutChanged = true
    }
    terminal.options.cursorStyle = current.cursorStyle
    terminal.options.cursorBlink = current.cursorBlink
    terminal.options.scrollback = current.scrollback
    terminal.options.scrollOnUserInput = current.scrollOnInput
    terminal.options.scrollSensitivity = current.scrollSpeed
    // 背景：外层盖几个颜色变量，再按共享组件的同一套规则重算主题（界面主题切换时它自己也会重算，两边一致）。
    try {
      terminal.options.theme = createTerminalTheme(terminal.element ?? wrapper)
    } catch {
      /* 主题算不出来就保持原样 */
    }
    if (layoutChanged) api.fit()
  }, [])

  React.useEffect(() => {
    applyAppearance()
  }, [
    applyAppearance,
    prefs.fontSize,
    prefs.lineHeight,
    prefs.cursorStyle,
    prefs.cursorBlink,
    prefs.background,
    prefs.scrollback,
    prefs.scrollOnInput,
    prefs.scrollSpeed,
  ])

  // 切到这个标签时把键盘焦点给终端。
  React.useEffect(() => {
    if (active) apiRef.current?.focus()
  }, [active])

  const send = React.useCallback((data: string) => service.write(id, data), [service, id])

  const repaint = React.useCallback(() => {
    const api = apiRef.current
    if (!api) return
    try {
      api.terminal.reset()
    } catch {
      /* 还没就绪 */
    }
    api.fit()
    api.write(service.screen(id))
  }, [service, id])

  React.useImperativeHandle(
    ref,
    () => ({
      send,
      paste: (text: string) => {
        if (!text) return
        const terminal = apiRef.current?.terminal
        if (terminal) terminal.paste(text)
        else send(text)
        apiRef.current?.focus()
      },
      focus: () => apiRef.current?.focus(),
      repaint,
    }),
    [repaint, send]
  )

  // 拖进 / 粘贴进来的文件：先存到跑终端的那台机器上，再把带双引号的完整路径敲进去——和 Windows 把文件拖进
  // 命令行窗口一样（Claude Code 看到图片路径就当成贴进来的图）。网页拿不到文件在本机的路径，终端也可能跑在
  // 另一台机器上，所以只能这样。
  const pasteFiles = React.useCallback(
    async (files: File[]) => {
      if (files.length === 0) return
      window.clearTimeout(fileTransferTimerRef.current)
      setFileTransfer({ phase: "uploading", label: files.length === 1 ? files[0]!.name : _t("transfer.filesCount", { count: files.length }) })
      try {
        const paths: string[] = []
        for (const file of files) paths.push(await service.drop(id, file))
        const text = paths.map((path) => `"${path}"`).join(" ")
        const terminal = apiRef.current?.terminal
        if (terminal) terminal.paste(text)
        apiRef.current?.focus()
        setFileTransfer(null)
      } catch (error) {
        setFileTransfer({ phase: "error", message: error instanceof Error ? error.message : _t("transfer.failed") })
        fileTransferTimerRef.current = window.setTimeout(() => setFileTransfer(null), 6000)
      }
    },
    [service, id]
  )

  React.useEffect(() => () => window.clearTimeout(fileTransferTimerRef.current), [])

  const handleDragOver = React.useCallback((event: React.DragEvent<HTMLDivElement>) => {
    if (!draggingFiles(event.dataTransfer)) return
    event.preventDefault()
    event.dataTransfer.dropEffect = "copy"
    setFileTransfer((current) => (current?.phase === "uploading" ? current : { phase: "hover" }))
  }, [])

  const handleDragLeave = React.useCallback((event: React.DragEvent<HTMLDivElement>) => {
    const next = event.relatedTarget as Node | null
    if (next && wrapperRef.current?.contains(next)) return
    setFileTransfer((current) => (current?.phase === "hover" ? null : current))
  }, [])

  const handleDrop = React.useCallback(
    (event: React.DragEvent<HTMLDivElement>) => {
      if (!draggingFiles(event.dataTransfer)) return
      event.preventDefault()
      void pasteFiles(Array.from(event.dataTransfer.files))
    },
    [pasteFiles]
  )

  // 剪贴板里只有图片（截图）时，Ctrl+V 的 paste 事件里没有文字，xterm 什么都不做：这里接过来，按拖文件同一条路
  // 敲路径。有文字时照旧交给 xterm。
  const handlePasteCapture = React.useCallback(
    (event: React.ClipboardEvent<HTMLDivElement>) => {
      const data = event.clipboardData
      if (!data || data.getData("text/plain")) return
      const files = Array.from(data.files ?? [])
      if (files.length === 0) return
      event.preventDefault()
      event.stopPropagation()
      const now = new Date()
      void pasteFiles(
        files.map((file) => {
          const name = pastedFileName(file, now)
          return name === file.name ? file : new File([file], name, { type: file.type })
        })
      )
    },
    [pasteFiles]
  )

  const handleReady = React.useCallback(
    (api: TerminalTabSurfaceApi) => {
      apiRef.current = api
      const disposeOsc52 = setupOsc52Clipboard(api.terminal)
      const selection = api.terminal.onSelectionChange(() => {
        if (prefsRef.current.copyOnSelect && api.terminal.hasSelection()) {
          void copyTextToClipboard(api.terminal.getSelection())
        }
      })
      // 复制 / 粘贴快捷键对齐 Windows Terminal（Ctrl+V 粘贴、有选区时 Ctrl+C 复制…，见 terminal-keys.ts）。
      installTerminalKeys(api.terminal)
      applyAppearance()
      const pending = pendingRef.current
      if (pending) {
        pendingRef.current = ""
        api.write(pending)
      }
      surfaceCleanupRef.current?.()
      surfaceCleanupRef.current = () => {
        disposeOsc52()
        selection.dispose()
      }
    },
    [applyAppearance]
  )

  const handleResize = React.useCallback(
    (size: { cols: number; rows: number }) => service.resize(id, size.cols, size.rows),
    [service, id]
  )

  const background = terminalBackground(prefs.background)
  const style = background.background
    ? ({
        background: background.background,
        color: background.foreground,
        "--terminal-background": background.background,
        "--background": background.background,
        "--foreground": background.foreground,
      } as React.CSSProperties)
    : undefined

  return (
    <div
      ref={wrapperRef}
      className={cn("relative size-full min-h-0 min-w-0 overflow-hidden", className)}
      style={style}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      onPasteCapture={handlePasteCapture}
    >
      <TerminalTabSurface
        autoFocus={active}
        options={
          session.os === "windows"
            ? { windowsPty: { backend: "conpty" }, fontSize: prefs.fontSize }
            : { fontSize: prefs.fontSize }
        }
        labels={{ loading: <PanelLoadingState label={_t("view.connecting")} delayMs={0} /> }}
        onData={send}
        onResize={handleResize}
        onReady={handleReady}
        className={background.background ? "bg-transparent text-inherit" : "bg-transparent"}
      />
      {fileTransfer ? (
        <div className="pointer-events-none absolute inset-x-0 bottom-2 flex justify-center">
          <span
            className={cn(
              "rounded-md border bg-background/95 px-2 py-0.5 text-caption shadow-raised",
              fileTransfer.phase === "error" ? "border-destructive/40 text-destructive" : "text-foreground"
            )}
          >
            {fileTransfer.phase === "hover"
              ? _t("view.dropHint")
              : fileTransfer.phase === "uploading"
                ? _t("transfer.sending", { label: fileTransfer.label })
                : fileTransfer.message}
          </span>
        </div>
      ) : null}
    </div>
  )
})
