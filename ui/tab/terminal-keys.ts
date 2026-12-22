// 从旧版 apps/vantaloom/features/terminal/ 原样搬来。
// 终端里的复制 / 粘贴快捷键，对齐 Windows Terminal：
//
//   Ctrl+V / Ctrl+Shift+V / Shift+Insert  粘贴
//   Ctrl+C（有选区时）/ Ctrl+Shift+C     复制选区；Ctrl+C 没有选区时照旧是中断
//
// 粘贴不自己读剪贴板：把这几个键从 xterm 手里放掉（返回 false、不 preventDefault），浏览器就
// 照常在 xterm 的输入框上触发 paste 事件，xterm 自己处理（括号粘贴、换行规整都是它的）。
// 以前 xterm 把 Ctrl+V 当成控制字符 ^V 发给了程序，所以「粘贴没反应」。这条路也不需要
// navigator.clipboard——那个只在 https / localhost 上可用，经端口映射打开的 http 页面上没有。
// macOS 的 Cmd+V 本来就不归 xterm 管。

import type { TerminalTabSurfaceApi } from "../terminal-tab-group"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"

import { terminalKeyAction } from "./terminal-key-action"

type Terminal = TerminalTabSurfaceApi["terminal"]

/** 给一个 xterm 装上上面那套按键（xterm 只认一个自定义按键处理器：别处不要再 attach）。 */
export function installTerminalKeys(terminal: Terminal): void {
  terminal.attachCustomKeyEventHandler((event) => {
    const action = terminalKeyAction(event)
    // keypress / keyup 里的粘贴键也不交给 xterm，免得它再补发一个 ^V。
    if (
      action === null &&
      event.type !== "keydown" &&
      (event.ctrlKey || event.shiftKey) &&
      !event.altKey &&
      !event.metaKey &&
      (event.code === "KeyV" || event.code === "Insert")
    ) {
      return false
    }
    switch (action) {
      case "paste":
        // 不 preventDefault：浏览器接着在 xterm 的输入框上触发 paste 事件。
        return false
      case "copy":
        if (terminal.hasSelection()) void copyTextToClipboard(terminal.getSelection())
        event.preventDefault()
        return false
      case "copy-if-selection":
        if (!terminal.hasSelection()) return true // 没有选区：照旧发 ^C 中断
        void copyTextToClipboard(terminal.getSelection())
        terminal.clearSelection()
        event.preventDefault()
        return false
      default:
        return true
    }
  })
}
