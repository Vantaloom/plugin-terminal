// 终端的显示偏好：字号、背景、光标……所有终端共用一份，存在后端界面状态 builtin.tab-terminal / prefs（L73），跟着用户走；
// 以前记在这台设备的 localStorage（vtl.v3.terminal.prefs），连上后端时迁一次。
// 从旧版 apps/vantaloom/features/terminal-station/station-prefs.ts 搬来（只留偏好；终端清单、文件夹、右栏这些界面
// 状态工作台用不着：一个终端就是一个标签）。钩子在 use-terminal-prefs.ts；这里是纯模块。

import { parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import { MESSAGES } from "./i18n"

export type TerminalBackgroundId = "theme" | "black" | "navy" | "forest" | "paper" | "white"

export type TerminalBackground = {
  id: TerminalBackgroundId
  label: string
  /** 空 = 跟随界面主题。 */
  background?: string
  foreground?: string
}

export const TERMINAL_BACKGROUNDS: TerminalBackground[] = [
  { id: "theme", label: MESSAGES.zh["bg.followTheme"] },
  { id: "black", label: MESSAGES.zh["bg.black"], background: "#0b0b0c", foreground: "#e7e7e4" },
  { id: "navy", label: MESSAGES.zh["bg.navy"], background: "#0f1729", foreground: "#dbe4f3" },
  { id: "forest", label: MESSAGES.zh["bg.forest"], background: "#0f1f1a", foreground: "#d3e7da" },
  { id: "paper", label: MESSAGES.zh["bg.warmWhite"], background: "#f6f1e7", foreground: "#2b2a27" },
  { id: "white", label: MESSAGES.zh["bg.white"], background: "#ffffff", foreground: "#1f2328" },
]

export type TerminalPrefs = {
  fontSize: number
  background: TerminalBackgroundId
  cursorStyle: "block" | "bar" | "underline"
  cursorBlink: boolean
  lineHeight: number
  copyOnSelect: boolean
  /** 往回翻能看多少行（xterm scrollback）。 */
  scrollback: number
  /** 往上翻着的时候一打字就跳回最底下。 */
  scrollOnInput: boolean
  /** 滚轮速度倍数。 */
  scrollSpeed: number
}

export const LINE_HEIGHTS = [1, 1.15, 1.25, 1.4] as const
export const SCROLLBACK_OPTIONS = [5_000, 10_000, 25_000, 50_000] as const
export const SCROLL_SPEED_OPTIONS = [1, 1.5, 2, 3] as const
export const CURSOR_STYLES: { value: TerminalPrefs["cursorStyle"]; label: string }[] = [
  { value: "block", label: MESSAGES.zh["cursor.block"] },
  { value: "bar", label: MESSAGES.zh["cursor.bar"] },
  { value: "underline", label: MESSAGES.zh["cursor.underline"] },
]

export const FONT_SIZE_MIN = 8
export const FONT_SIZE_MAX = 28

export const TERMINAL_PREFS_KEY = "prefs"
const LEGACY_PREFS = "vtl.v3.terminal.prefs"

const DEFAULTS: TerminalPrefs = {
  fontSize: 13,
  background: "theme",
  cursorStyle: "block",
  cursorBlink: true,
  lineHeight: 1.25,
  copyOnSelect: false,
  scrollback: 5_000,
  scrollOnInput: true,
  scrollSpeed: 1,
}

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value))
}

/** 存的值 → 偏好：每一项按范围取，缺的、越界的用默认。 */
export function sanitizeTerminalPrefs(raw: unknown): TerminalPrefs {
  const base = DEFAULTS
  if (!raw || typeof raw !== "object") return base
  const value = raw as Partial<TerminalPrefs>
  return {
    fontSize: typeof value.fontSize === "number" ? clamp(Math.round(value.fontSize), FONT_SIZE_MIN, FONT_SIZE_MAX) : base.fontSize,
    background: TERMINAL_BACKGROUNDS.some((item) => item.id === value.background) ? value.background! : base.background,
    cursorStyle: value.cursorStyle === "bar" || value.cursorStyle === "underline" ? value.cursorStyle : "block",
    cursorBlink: typeof value.cursorBlink === "boolean" ? value.cursorBlink : base.cursorBlink,
    lineHeight: typeof value.lineHeight === "number" ? clamp(value.lineHeight, 1, 1.8) : base.lineHeight,
    copyOnSelect: Boolean(value.copyOnSelect),
    scrollback: SCROLLBACK_OPTIONS.find((item) => item === value.scrollback) ?? base.scrollback,
    scrollOnInput: typeof value.scrollOnInput === "boolean" ? value.scrollOnInput : base.scrollOnInput,
    scrollSpeed: SCROLL_SPEED_OPTIONS.find((item) => item === value.scrollSpeed) ?? base.scrollSpeed,
  }
}

export const TERMINAL_UI_STATE: UiStateBinding = {
  namespace: "builtin.tab-terminal",
  legacy: {
    keys: [LEGACY_PREFS],
    read: (get) => {
      const prefs = parseLegacyJson(get(LEGACY_PREFS))
      return prefs === undefined ? {} : { [TERMINAL_PREFS_KEY]: sanitizeTerminalPrefs(prefs) }
    },
  },
}

export function terminalBackground(id: TerminalBackgroundId): TerminalBackground {
  return TERMINAL_BACKGROUNDS.find((item) => item.id === id) ?? TERMINAL_BACKGROUNDS[0]!
}
