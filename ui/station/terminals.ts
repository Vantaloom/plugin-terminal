// 左轨「终端」的终端：终端会话服务里的全部终端——左轨开的（用户终端，不属于会话）和会话里的（智能体终端，L62）
// 是同一份清单。路由 /terminals/<终端>。

import * as React from "react"
import { useWorkbench } from "@vantaloom/workbench-kernel"

import { type TerminalCreateOptions, type TerminalSession, useTerminalSessions } from "../sessions/api"

export const TERMINAL_ROUTE_PREFIX = "/terminals/"

export function terminalRoute(id: string): string {
  return `${TERMINAL_ROUTE_PREFIX}${encodeURIComponent(id)}`
}

export function terminalIdOf(route: string): string | null {
  return route.startsWith(TERMINAL_ROUTE_PREFIX) ? decodeURIComponent(route.slice(TERMINAL_ROUTE_PREFIX.length)) : null
}

/** 全部终端，先开的在前。 */
export function useTerminals(): readonly TerminalSession[] {
  const service = useTerminalSessions()
  const subscribe = React.useCallback((listener: () => void) => service.subscribe(listener), [service])
  return React.useSyncExternalStore(subscribe, service.list, service.list)
}

/** 新建一个终端并切到它（不问开在哪：自己 cd 过去；要开在某个目录，在右侧「文件」里右键它）。 */
export function useOpenTerminal(): (options?: TerminalCreateOptions) => void {
  const ctx = useWorkbench()
  const service = useTerminalSessions()
  return React.useCallback(
    (options: TerminalCreateOptions = {}) => {
      const created = service.create("", options)
      ctx.shell.navigate(terminalRoute(created.id))
      ctx.shell.record("terminal", `新建终端 ${created.id}${options.dir ? `（${options.dir}）` : ""}`)
    },
    [ctx, service]
  )
}
