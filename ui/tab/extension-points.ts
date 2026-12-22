// 终端插件（builtin.tab-terminal）扩展点：终端分屏拖拽宿主/窗格 DOM 属性、分屏投递事件与拖拽载荷扩展。

import type { SplitSide } from "@vantaloom/plugin-sdk/shared/workbench-drag"

export const TERMINAL_HOST_DROP_ATTR = "data-vtl-drop-terminal-host"
export const TERMINAL_PANE_DROP_ATTR = "data-vtl-drop-terminal-pane"
export const TERMINAL_SPLIT_DROP_TARGET_ID = "terminal-split"

export const TERMINAL_EVENTS = {
  splitInto: "terminal/split-into",
} as const

export interface TerminalSplitIntoEvent {
  hostId: string
  paneSessionId: string
  addedSessionIds: readonly string[]
  side: SplitSide
}

declare module "cordis" {
  interface Events {
    "terminal/split-into"(event: TerminalSplitIntoEvent): void
  }
}

declare module "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points" {
  interface WorkbenchDragPayload {
    /** 若提供（非空），允许拖入已打开的终端窗格按方位创建分屏。 */
    terminalSplitSessionIds?: readonly string[]
  }
}
