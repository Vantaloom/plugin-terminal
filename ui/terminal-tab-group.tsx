import type { FitAddon } from "@xterm/addon-fit"
import type { SearchAddon } from "@xterm/addon-search"
import type { WebLinksAddon } from "@xterm/addon-web-links"
import type { IDisposable, ITheme, ITerminalOptions, Terminal } from "@xterm/xterm"
import * as React from "react"

import { cn } from "@vantaloom/ui/lib/utils"

type TerminalTabStatus = "idle" | "running" | "success" | "error"

type TerminalTabSession = {
  id: string
  title: string
  shell?: string
  cwd?: string
  status?: TerminalTabStatus
  closable?: boolean
  disabled?: boolean
  aiControlled?: boolean
  controller?: string
  initialOutput?: string | string[]
  /** 连续性快照捕获时的行列（0.15.25）：快照必须按同尺寸还原——SerializeAddon
   *  的输出进不同尺寸的终端会被重新硬折行，alt-screen TUI 内容直接碎掉。 */
  initialSize?: { cols: number; rows: number }
  options?: Partial<ITerminalOptions>
}

type TerminalTabSurfaceApi = {
  terminal: Terminal
  fitAddon?: FitAddon
  searchAddon?: SearchAddon
  webLinksAddon?: WebLinksAddon
  fit: () => void
  focus: () => void
  clear: () => void
  write: (data: string, callback?: () => void) => void
  writeln: (data: string) => void
  /** Serialize the full screen+scrollback state (SerializeAddon) — the basis of
   *  remount continuity: a snapshot restores instantly instead of replaying the
   *  raw byte history through the parser. */
  serialize: () => string
}

type TerminalTabSurfaceLabels = {
  loading: React.ReactNode
}

type TerminalTabSurfaceProps = Omit<
  React.HTMLAttributes<HTMLDivElement>,
  "onResize"
> & {
  initialOutput?: string | string[]
  /** initialOutput（连续性快照）捕获时的行列——写入前先 resize 到它。 */
  initialSize?: { cols: number; rows: number }
  data?: string | string[]
  dataKey?: React.Key
  options?: Partial<ITerminalOptions>
  readOnly?: boolean
  autoFocus?: boolean
  localEcho?: boolean
  onData?: (data: string) => void
  onResize?: (size: { cols: number; rows: number }) => void
  onReady?: (api: TerminalTabSurfaceApi) => void
  /** Called synchronously right BEFORE the xterm instance is disposed (surface
   *  unmount). The only moment a continuity snapshot can be captured: React
   *  cleans up children first, so by the time a parent's cleanup runs the
   *  terminal is already gone. */
  onBeforeDispose?: (api: TerminalTabSurfaceApi) => void
  labels?: Partial<TerminalTabSurfaceLabels>
  terminalClassName?: string
}

const defaultLabels: TerminalTabSurfaceLabels = {
  loading: "Starting terminal...",
}

function getCssVar(style: CSSStyleDeclaration, name: string, fallback: string) {
  const value = style.getPropertyValue(name).trim()

  return value || fallback
}

function resolveCssValue(element: HTMLElement, value: string) {
  const style = getComputedStyle(element)

  return value.replace(/var\((--[a-zA-Z0-9-_]+)(?:,[^)]+)?\)/g, (_, name) => {
    return style.getPropertyValue(name).trim() || ""
  })
}

function createTerminalFontFamily(element: HTMLElement) {
  const style = getComputedStyle(element)
  const terminalFallback =
    '"Cascadia Mono", "Cascadia Code", Consolas, "SFMono-Regular", "Liberation Mono", monospace'
  const fallback = terminalFallback
  const rawValue = getCssVar(style, "--font-family-mono", fallback)
  const resolvedValue = resolveCssValue(element, rawValue).trim()

  // 主题 mono（VantaMono）优先；Cascadia 系列只作缺字回退。
  return `${resolvedValue || terminalFallback}, "Cascadia Mono", "Cascadia Code", Consolas`
}

function createTerminalTheme(element: HTMLElement): ITheme {
  const style = getComputedStyle(element)
  const foreground = getCssVar(style, "--foreground", "#18181b")
  const background = getCssVar(
    style,
    "--terminal-background",
    getCssVar(style, "--background", "#ffffff")
  )
  const cursorAccent =
    background === "transparent"
      ? getCssVar(style, "--background", "#ffffff")
      : background
  const muted = getCssVar(style, "--muted-foreground", "#71717a")
  const border = getCssVar(style, "--border", "#e4e4e7")
  // 选区（#92）：与全局 ::selection 同一个半透明色，不改字色（终端里的彩色输出
  // 选中后仍是原来的颜色）。
  const selection = getCssVar(style, "--selection", "rgba(104, 92, 220, 0.24)")

  return {
    background,
    foreground,
    cursor: foreground,
    cursorAccent,
    selectionBackground: selection,
    scrollbarSliderBackground: `color-mix(in oklch, ${border} 78%, transparent)`,
    scrollbarSliderHoverBackground: border,
    black: foreground,
    red: getCssVar(style, "--terminal-red", "#bf616a"),
    green: getCssVar(style, "--terminal-green", "#5e8c61"),
    yellow: getCssVar(style, "--terminal-yellow", "#b06f3c"),
    blue: getCssVar(style, "--terminal-blue", "#5e81ac"),
    magenta: getCssVar(style, "--terminal-magenta", "#b48ead"),
    cyan: getCssVar(style, "--terminal-cyan", "#4c8da8"),
    white: background,
    brightBlack: muted,
    brightRed: getCssVar(style, "--terminal-bright-red", "#d06f79"),
    brightGreen: getCssVar(style, "--terminal-bright-green", "#6b9a70"),
    brightYellow: getCssVar(style, "--terminal-bright-yellow", "#c2824b"),
    brightBlue: getCssVar(style, "--terminal-bright-blue", "#6f91ba"),
    brightMagenta: getCssVar(style, "--terminal-bright-magenta", "#c19ac0"),
    brightCyan: getCssVar(style, "--terminal-bright-cyan", "#5aa0b8"),
    brightWhite: foreground,
  }
}

function toOutputArray(output?: string | string[]) {
  if (output === undefined) {
    return []
  }

  return Array.isArray(output) ? output : [output]
}

function TerminalTabSurface({
  initialOutput,
  initialSize,
  data,
  dataKey,
  options,
  readOnly = false,
  autoFocus = false,
  localEcho = false,
  onData,
  onResize,
  onReady,
  onBeforeDispose,
  labels: labelsProp,
  className,
  terminalClassName,
  ...props
}: TerminalTabSurfaceProps) {
  const labels = React.useMemo(
    () => ({ loading: defaultLabels.loading, ...labelsProp }),
    [labelsProp]
  )
  const rootRef = React.useRef<HTMLDivElement>(null)
  const terminalRef = React.useRef<Terminal | null>(null)
  const fitAddonRef = React.useRef<FitAddon | undefined>(undefined)
  const onDataRef = React.useRef(onData)
  const onResizeRef = React.useRef(onResize)
  const onReadyRef = React.useRef(onReady)
  const onBeforeDisposeRef = React.useRef(onBeforeDispose)
  const surfaceApiRef = React.useRef<TerminalTabSurfaceApi | null>(null)
  const optionsRef = React.useRef(options)
  const readOnlyRef = React.useRef(readOnly)
  const localEchoRef = React.useRef(localEcho)
  const autoFocusRef = React.useRef(autoFocus)
  // Mount-time value only: the terminal is created exactly once per mount, so
  // later prop identity changes must not re-run setup.
  const initialOutputRef = React.useRef(initialOutput)
  const initialSizeRef = React.useRef(initialSize)
  const dataKeyRef = React.useRef<React.Key | undefined>(undefined)
  const initializedRef = React.useRef(false)
  const [ready, setReady] = React.useState(false)

  React.useEffect(() => {
    onDataRef.current = onData
    onResizeRef.current = onResize
    onReadyRef.current = onReady
    onBeforeDisposeRef.current = onBeforeDispose
    optionsRef.current = options
    readOnlyRef.current = readOnly
    localEchoRef.current = localEcho
    autoFocusRef.current = autoFocus
  }, [autoFocus, localEcho, onBeforeDispose, onData, onReady, onResize, options, readOnly])

  // The setup effect runs ONCE per mount. It used to depend on
  // [autoFocus, initialOutput] — every tab switch flipped autoFocus on both
  // panels, disposing and recreating the xterm instance (loading overlay
  // flash + blank scrollback + refit), defeating the display:none keep-alive
  // strategy below. This was the primary flicker source.
  React.useEffect(() => {
    let disposed = false
    const disposables: IDisposable[] = []
    let resizeObserver: ResizeObserver | undefined
    let visibilityObserver: IntersectionObserver | undefined

    async function setupTerminal() {
      const root = rootRef.current

      if (!root || initializedRef.current) {
        return
      }

      initializedRef.current = true

      const [
        { Terminal },
        { FitAddon },
        { SearchAddon },
        { WebLinksAddon },
        { Unicode11Addon },
        { SerializeAddon },
        { ClipboardAddon },
      ] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
        import("@xterm/addon-search"),
        import("@xterm/addon-web-links"),
        import("@xterm/addon-unicode11"),
        import("@xterm/addon-serialize"),
        import("@xterm/addon-clipboard"),
      ])

      if (disposed || !rootRef.current) {
        return
      }

      const terminal = new Terminal({
        convertEol: false,
        cursorBlink: true,
        cursorStyle: "block",
        drawBoldTextInBrightColors: false,
        fontFamily: createTerminalFontFamily(rootRef.current),
        fontSize: 13,
        letterSpacing: 0,
        lineHeight: 1.25,
        macOptionIsMeta: true,
        minimumContrastRatio: 4.5,
        scrollback: 5000,
        theme: createTerminalTheme(rootRef.current),
        ...optionsRef.current,
        allowTransparency: true,
        // Unicode11Addon 走的 terminal.unicode 是 xterm 的 proposed API：不开
        // 这个开关 loadAddon 直接抛错、整个初始化中断 = 永远卡在「正在启动
        // 终端」（0.15.20 引入 addon 时漏的，0.15.23 修）。
        allowProposedApi: true,
      })
      const fitAddon = new FitAddon()
      const searchAddon = new SearchAddon()
      const webLinksAddon = new WebLinksAddon()
      const unicode11Addon = new Unicode11Addon()
      const serializeAddon = new SerializeAddon()
      const clipboardAddon = new ClipboardAddon()

      terminal.loadAddon(fitAddon)
      terminal.loadAddon(searchAddon)
      terminal.loadAddon(webLinksAddon)
      // Unicode 11 width tables: CJK/emoji cell widths match what modern TUIs
      // (and their host terminals) assume — without this, wide glyphs misalign
      // box-drawing layouts (htop/lazygit) on the built-in V6 tables.
      terminal.loadAddon(unicode11Addon)
      terminal.unicode.activeVersion = "11"
      terminal.loadAddon(serializeAddon)
      // OSC 52 clipboard writes — copy from remote tmux/vim lands in the real
      // system clipboard like Windows Terminal/ghostty.
      terminal.loadAddon(clipboardAddon)
      terminal.open(rootRef.current)

      // GPU renderer (what VS Code/code-server run). Must load after open().
      // On context loss (GPU reset / too many contexts): dispose the addon so
      // xterm falls back to the DOM renderer, repaint the viewport (the DOM
      // renderer starts from a stale last-GPU-frame otherwise), then try to
      // reacquire the GPU once — a driver reset is usually transient.
      try {
        const { WebglAddon } = await import("@xterm/addon-webgl")
        if (!disposed) {
          let webglRetried = false
          const loadWebgl = () => {
            const webglAddon = new WebglAddon()
            webglAddon.onContextLoss(() => {
              webglAddon.dispose()
              try {
                terminal.refresh(0, terminal.rows - 1)
              } catch {
                // rows can be 0 while hidden.
              }
              if (!webglRetried && !disposed) {
                webglRetried = true
                window.setTimeout(() => {
                  if (disposed) return
                  try {
                    loadWebgl()
                  } catch {
                    // Permanent DOM renderer fallback.
                  }
                }, 3_000)
              }
            })
            terminal.loadAddon(webglAddon)
          }
          loadWebgl()
        }
      } catch {
        // WebGL2 unavailable — DOM renderer fallback.
      }
      if (disposed) {
        terminal.dispose()
        return
      }

      terminalRef.current = terminal
      fitAddonRef.current = fitAddon
      setReady(true)

      // ── 连续性快照还原（0.15.25 尺寸修正）──
      // 快照必须按「捕获时的行列」还原：SerializeAddon 输出进不同尺寸的终端
      // 会被重新硬折行，alt-screen TUI（claude/htop）内容直接碎掉。顺序：
      // resize 到快照尺寸 → 写入（异步解析，用 write 回调排序）→ 写完再 fit
      // 回容器实际尺寸。写入期间挂起一切 fit（初始 fit / ResizeObserver /
      // IntersectionObserver），否则 rAF 里的 fit 会在解析中途改尺寸。
      const initialChunks = toOutputArray(initialOutputRef.current)
      let restorePending = initialChunks.length > 0

      let fitQueued = false
      function fitTerminal() {
        // Coalesce bursts: panel drags emit many ResizeObserver callbacks per
        // frame, and each fit is a full reflow.
        if (fitQueued) {
          return
        }
        fitQueued = true
        requestAnimationFrame(() => {
          fitQueued = false
          if (restorePending) {
            // 快照还没写完：写完回调会做最终 fit。
            return
          }
          const root = rootRef.current
          if (!root || !root.isConnected) {
            return
          }
          // 过渡期护栏（0.15.25）：卸载/折叠/布局动画中的盒子会短暂变得极小，
          // 跟着 fit 会把 PTY 一路改小（TUI 真按十几列重排 = 被挤成窄条的根
          // 因），随后的卸载快照还会把残骸定格进连续性缓存。小于最小可用面
          // 积时保持上次尺寸不动，布局落定后 ResizeObserver 自然再 fit。
          const rect = root.getBoundingClientRect()
          if (rect.width < 160 || rect.height < 80) {
            return
          }
          try {
            fitAddon.fit()
            onResizeRef.current?.({ cols: terminal.cols, rows: terminal.rows })
          } catch {
            // xterm can briefly report zero dimensions while a tab is hidden.
          }
        })
      }

      if (restorePending) {
        const size = initialSizeRef.current
        if (size && size.cols > 4 && size.rows > 1) {
          try {
            terminal.resize(size.cols, size.rows)
          } catch {
            // Invalid dims — restore at default size, the final fit reflows.
          }
        }
        initialChunks.forEach((chunk, index) => {
          if (index === initialChunks.length - 1) {
            terminal.write(chunk, () => {
              restorePending = false
              fitTerminal()
            })
          } else {
            terminal.write(chunk)
          }
        })
      }

      fitTerminal()

      resizeObserver = new ResizeObserver(fitTerminal)
      resizeObserver.observe(rootRef.current)

      // Hidden→visible recovery: ancestors can hide this terminal in ways the
      // tab panel's display:none handler never sees (pane-embed switches,
      // conditional layout slots, auto-hidden IDE terminal). A zero-box canvas
      // skips rendering and comes back stale; on re-entry re-measure and
      // repaint. IntersectionObserver fires for display:none/offscreen
      // transitions; fit+refresh are cheap and idempotent, so double-firing
      // alongside the tab-switch handler is harmless.
      let wasIntersecting = false
      visibilityObserver = new IntersectionObserver((entries) => {
        const entry = entries[entries.length - 1]
        if (!entry) {
          return
        }
        if (entry.isIntersecting && !wasIntersecting) {
          requestAnimationFrame(() => {
            const root = rootRef.current
            if (restorePending || !root || !root.isConnected) {
              return
            }
            const rect = root.getBoundingClientRect()
            if (rect.width < 160 || rect.height < 80) {
              return
            }
            try {
              fitAddon.fit()
              terminal.refresh(0, terminal.rows - 1)
            } catch {
              // Zero dimensions mid-transition — the next resize refits.
            }
          })
        }
        wasIntersecting = entry.isIntersecting
      })
      visibilityObserver.observe(rootRef.current)

      disposables.push(
        terminal.onData((input) => {
          if (readOnlyRef.current) {
            return
          }

          if (localEchoRef.current) {
            if (input === "\r") {
              terminal.write("\r\n")
            } else if (input === "\u007F") {
              terminal.write("\b \b")
            } else {
              terminal.write(input)
            }
          }

          onDataRef.current?.(input)
        })
      )

      const api: TerminalTabSurfaceApi = {
        terminal,
        fitAddon,
        searchAddon,
        webLinksAddon,
        fit: fitTerminal,
        focus: () => terminal.focus(),
        clear: () => terminal.clear(),
        write: (chunk, callback) => terminal.write(chunk, callback),
        writeln: (chunk) => terminal.writeln(chunk),
        serialize: () => serializeAddon.serialize(),
      }
      surfaceApiRef.current = api
      onReadyRef.current?.(api)

      if (autoFocusRef.current) {
        terminal.focus()
      }
    }

    void setupTerminal()

    // Theme follow: recompute on <html> class/style changes, but only touch
    // the terminal when the resolved colors actually changed — assigning
    // options.theme forces a full repaint of EVERY mounted terminal, and this
    // observer fires for unrelated attribute churn (scroll locks etc.).
    let lastThemeJson = ""
    const observer = new MutationObserver(() => {
      const terminal = terminalRef.current
      const root = rootRef.current

      if (!terminal || !root) {
        return
      }

      const theme = createTerminalTheme(root)
      const themeJson = JSON.stringify(theme)
      if (themeJson === lastThemeJson) {
        return
      }
      lastThemeJson = themeJson
      terminal.options.theme = theme
    })

    observer.observe(document.documentElement, {
      // data-vtl-theme 必须在列：果冻开关切换时 class 不变，只有这个属性动
      // ——漏了它 = 终端 ANSI 色板冻在旧主题（0.16.28 根修；0.16.29 拆亮暗
      // 后依旧成立：jelly 开关会换 --terminal-* 的取值）。上面的 JSON 去重
      // 挡住无关属性抖动的全量重绘，保留。
      attributeFilter: ["class", "style", "data-vtl-theme"],
      attributes: true,
    })

    return () => {
      disposed = true
      observer.disconnect()
      resizeObserver?.disconnect()
      visibilityObserver?.disconnect()
      // Continuity snapshot window: the LAST moment the buffer state exists.
      // (React cleans up children before parents, so a parent hoping to
      // serialize in its own cleanup would find a disposed terminal.)
      if (surfaceApiRef.current) {
        try {
          onBeforeDisposeRef.current?.(surfaceApiRef.current)
        } catch {
          // Snapshot capture is best-effort; disposal must proceed.
        }
      }
      surfaceApiRef.current = null
      for (const disposable of disposables) {
        disposable.dispose()
      }
      terminalRef.current?.dispose()
      terminalRef.current = null
      fitAddonRef.current = undefined
      initializedRef.current = false
      setReady(false)
    }
  }, [])

  React.useEffect(() => {
    const terminal = terminalRef.current

    if (!terminal || dataKeyRef.current === dataKey) {
      return
    }

    dataKeyRef.current = dataKey

    for (const chunk of toOutputArray(data)) {
      terminal.write(chunk)
    }
  }, [data, dataKey])

  return (
    <div
      data-slot="terminal-tab-surface"
      className={cn(
        "relative size-full min-h-0 overflow-hidden bg-background text-foreground",
        className
      )}
      {...props}
    >
      <div
        ref={rootRef}
        className={cn(
          "vtl-terminal-xterm size-full overflow-hidden p-1.5 font-mono",
          "[&_.xterm]:h-full [&_.xterm]:p-0 [&_.xterm-viewport]:!bg-transparent",
          "[&_.xterm-screen]:!bg-transparent [&_.xterm-helper-textarea]:!outline-none",
          "[&_.xterm-viewport::-webkit-scrollbar]:w-2.5 [&_.xterm-viewport::-webkit-scrollbar-track]:bg-transparent",
          "[&_.xterm-viewport::-webkit-scrollbar-thumb]:rounded-full [&_.xterm-viewport::-webkit-scrollbar-thumb]:border-[3px]",
          "[&_.xterm-viewport::-webkit-scrollbar-thumb]:border-transparent [&_.xterm-viewport::-webkit-scrollbar-thumb]:bg-border [&_.xterm-viewport::-webkit-scrollbar-thumb]:bg-clip-content",
          terminalClassName
        )}
      />
      {!ready && (
        <div className="pointer-events-none absolute inset-0 grid place-items-center text-muted-foreground ui-text-code">
          {labels.loading}
        </div>
      )}
    </div>
  )
}

export {
  TerminalTabSurface,
  // 终端页给终端换背景（在外层覆盖几个颜色变量）之后要按同一套规则重算一遍主题。
  createTerminalTheme,
  type TerminalTabSession,
  type TerminalTabStatus,
  type TerminalTabSurfaceApi,
  type TerminalTabSurfaceLabels,
  type TerminalTabSurfaceProps,
}
