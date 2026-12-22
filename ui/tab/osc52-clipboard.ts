// 从旧版 apps/vantaloom/features/terminal/ 原样搬来。
import type { TerminalTabSurfaceApi } from "../terminal-tab-group"
import { copyTextToClipboard } from "@vantaloom/ui/lib/clipboard"

// ── OSC 52 剪贴板桥 ──
//
// 终端程序（vim / tmux / helix…）yank 一段选区时会发 OSC 52 写序列，把内容推给
// 系统剪贴板；没有这座桥，远端/本地会话里复制出来的东西永远留在终端里拿不出来。
// 走共享的 copyTextToClipboard（navigator.clipboard → textarea 兜底）。
//
// 两条硬约束：
//   · 写永远「吞掉」这条序列（返回 handled），base64 绝不能漏到屏幕上；
//   · 读请求（`52;c;?`）一律拒答。回它等于把剪贴板内容当成键盘输入喂回 PTY，
//     是教科书式的注入面——消费掉、不回任何字节。

type XtermTerminal = TerminalTabSurfaceApi["terminal"]

// 解码后封顶 4MB：一段 yank 再大也到不了这里，上限只为挡住失控的程序把一大坨
// base64 怼进来。字符上限按 base64 的 4/3 膨胀率反推。
const MAX_OSC52_DECODED_BYTES = 4 * 1024 * 1024
const MAX_OSC52_PAYLOAD_CHARS = Math.ceil((MAX_OSC52_DECODED_BYTES / 3) * 4)

function decodeBase64Utf8(payload: string): string | null {
  try {
    const binary = atob(payload)
    const bytes = new Uint8Array(binary.length)
    for (let i = 0; i < binary.length; i += 1) {
      bytes[i] = binary.charCodeAt(i)
    }
    // atob 给的是 Latin-1 字节串；OSC 52 的载荷是 UTF-8，必须按 UTF-8 解码，
    // 否则中文/emoji 复制出来是乱码。
    return new TextDecoder().decode(bytes)
  } catch {
    return null
  }
}

/**
 * 给 xterm 终端挂上 OSC 52 剪贴板处理器，返回卸载函数。
 *
 * 每个终端实例挂一次：布局切换会整棵重挂、换一个新的 Terminal，调用方要在拿到
 * 新实例时先卸旧的再挂新的。处理器本就随 Terminal.dispose() 一起消失，这里的
 * dispose 只是额外的洁癖（且对已销毁的终端安全——包了 try/catch）。
 */
export function setupOsc52Clipboard(terminal: XtermTerminal): () => void {
  // xterm 的 registerOscHandler 回调拿到的是标识符之后的整段，形如 `c;<base64>`。
  const handler = terminal.parser.registerOscHandler(52, (data) => {
    const separator = data.indexOf(";")
    if (separator === -1) {
      return false
    }
    const payload = data.slice(separator + 1)

    // 读请求：消费掉、绝不回答（注入面）。
    if (payload === "?") {
      return true
    }

    // 写请求（空载荷 = 清空剪贴板的意图，同样消费掉不回显）。
    if (payload && payload.length <= MAX_OSC52_PAYLOAD_CHARS) {
      const text = decodeBase64Utf8(payload)
      if (text) {
        // 尽力而为：不安全上下文 / 权限被拒都可能失败，静默吞掉——
        // 剪贴板写不进去不该让终端吐出错误序列。
        void copyTextToClipboard(text).catch(() => {})
      }
    }

    return true
  })

  return () => {
    try {
      handler.dispose()
    } catch {
      // 终端已销毁 —— 处理器随它一起没了。
    }
  }
}
