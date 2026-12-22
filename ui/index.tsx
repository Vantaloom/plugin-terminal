// 终端的界面：终端会话服务和设置页、右侧的终端标签、左栏的「终端」。各等各的服务，缺了会话界面时左栏的先不出现，其余照常。

import type { Context } from "@vantaloom/workbench-kernel"

import * as sessions from "./sessions/index"
import * as station from "./station/index"
import * as tab from "./tab/index"

export const provides = sessions.provides

export function apply(ctx: Context): void {
  ctx.plugin(sessions)
  ctx.plugin(tab)
  ctx.plugin(station)
}
