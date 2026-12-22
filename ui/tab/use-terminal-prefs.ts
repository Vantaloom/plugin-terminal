// 终端显示偏好的钩子：读写后端界面状态 builtin.tab-terminal / prefs（terminal-prefs.ts，L73）。

import * as React from "react"

import { useUiState } from "@vantaloom/plugin-sdk/plugins/settings/api"

import { sanitizeTerminalPrefs, TERMINAL_PREFS_KEY, TERMINAL_UI_STATE, type TerminalPrefs } from "./terminal-prefs"

/** 偏好 + 改（只给要改的几项；写后端，失败退回并弹错）。 */
export function useTerminalPrefs(): readonly [TerminalPrefs, (patch: Partial<TerminalPrefs>) => void] {
  const [prefs, set] = useUiState(TERMINAL_UI_STATE, TERMINAL_PREFS_KEY, sanitizeTerminalPrefs)
  const update = React.useCallback(
    (patch: Partial<TerminalPrefs>) => set((prev) => sanitizeTerminalPrefs({ ...prev, ...patch })),
    [set]
  )
  return [prefs, update] as const
}
