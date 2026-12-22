// 从旧版 apps/vantaloom/features/terminal/ 原样搬来。
// 终端按键的判定（纯函数，无依赖；terminal-keys.ts 用）。

export type KeyLike = Pick<
  KeyboardEvent,
  "type" | "key" | "code" | "ctrlKey" | "shiftKey" | "altKey" | "metaKey"
>

export type TerminalKeyAction = "paste" | "copy" | "copy-if-selection" | null

/** 这个按键在终端里该做什么（纯函数）。只看 keydown。 */
export function terminalKeyAction(event: KeyLike): TerminalKeyAction {
  if (event.type !== "keydown" || event.altKey || event.metaKey) return null
  const key = event.code
  if (event.ctrlKey && key === "KeyV") return "paste"
  if (event.shiftKey && !event.ctrlKey && key === "Insert") return "paste"
  if (event.ctrlKey && event.shiftKey && key === "KeyC") return "copy"
  if (event.ctrlKey && !event.shiftKey && key === "KeyC") return "copy-if-selection"
  return null
}
