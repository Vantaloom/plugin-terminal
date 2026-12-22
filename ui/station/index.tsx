// 终端（builtin.terminal-station）：左轨「审查」下面的「终端」——
//   · 内侧栏（panel.tsx）：和「会话」一样的列表（分屏的几个像文件夹一样捆成一组），标题行加号是新建菜单（缝 newMenu：
//     能连别的机器时「选机器 ▸ 终端」，否则直接列本机的终端）+「…」筛选；点一行主画布换成那个终端；
//   · 主画布（stage.tsx，/terminals/<终端>）：一整块终端，没有右侧多标签页；分屏在主画布里做（stage.tsx + store.ts）；
//   · 右侧「文件」里右键文件 / 文件夹「在这里打开终端」：从那个目录起步新开一个。
// 终端本身走服务 terminalSessions（全部终端：会话里开的也在这份清单里），每一栏是终端插件的 TerminalPane（和右侧终端标签同一份）。

import { SquareTerminalIcon } from "lucide-react"
import { type Context, Seam } from "@vantaloom/workbench-kernel"

import { FILE_NODE_ACTIONS, type FileNodeActionEntry } from "@vantaloom/plugin-sdk/plugins/companion-files/extension-points"
import {
  CONVERSATION_DELETE_GUARDS,
  type ConversationDeleteGuard,
} from "@vantaloom/plugin-sdk/plugins/conversation-data/extension-points"
import { folderTreeDropTarget } from "@vantaloom/plugin-sdk/plugins/drag-drop/api"
import { DROP_TARGETS } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { SHELL_SLOTS, STAGE_VIEWS, type StageViewEntry } from "@vantaloom/plugin-sdk/plugins/shell/extension-points"
import { registerMessages, t } from "@vantaloom/plugin-sdk/shared/i18n"
import { RailTerminalGlyph } from "@vantaloom/plugin-sdk/shared/sidebar-icons"

import { askDeleteTerminals, closeTerminalStationDialogs, TerminalStationDialogs } from "./conversation-dialogs"
import { conversationTerminalsDeleteGuard } from "./delete-guard"
import { type NewTerminalMenuProps, TERMINAL_STATION_SEAMS } from "./extension-points"
import { DefaultNewTerminalMenu } from "./new-menu"
import { TerminalsInnerPanel } from "./panel"
import { TerminalStage } from "./stage"
import { attachTerminalOrgState, clearSplits, pruneSplits } from "./store"
import { TERMINAL_ROUTE_PREFIX, terminalRoute } from "./terminals"
import { TERMINAL_STATION_UI_STATE } from "./ui-state"
import { MESSAGES, NS } from "./i18n"

/** 相对路径的上一级（"src/app/page.tsx" → "src/app"；根下的文件 → ""）。 */
function parentOf(path: string): string {
  const index = path.lastIndexOf("/")
  return index < 0 ? "" : path.slice(0, index)
}

export const inject = ["ui", "shell", "tabs", "terminalSessions", "conversations", "uiState", "machines"]

export function apply(ctx: Context): void {
  ctx.effect(() => registerMessages(NS, MESSAGES, "builtin.terminal-sessions"))
  ctx.effect(() => () => clearSplits(), "terminal-station.splits")
  // 文件夹与归属：后端界面状态 builtin.terminal-station / org（L73）。
  ctx.effect(() => attachTerminalOrgState(ctx.uiState.use(TERMINAL_STATION_UI_STATE)), "terminal-station.org-state")
  ctx.effect(() => () => closeTerminalStationDialogs(), "terminal-station.dialogs")
  // 终端归属的弹窗（分给会话、终端所属会话、删会话前问终端怎么办，L62）。
  ctx.ui.contributeSlot(SHELL_SLOTS.stageOverlay, {
    id: "terminal-station.conversation-dialogs",
    order: 40,
    render: () => <TerminalStationDialogs />,
  })
  ctx.ui.contribute<ConversationDeleteGuard>(
    CONVERSATION_DELETE_GUARDS,
    conversationTerminalsDeleteGuard(() => ctx.terminalSessions, askDeleteTerminals)
  )
  ctx.ui.contribute(DROP_TARGETS, folderTreeDropTarget("terminals"))
  ctx.ui.defineSeam(TERMINAL_STATION_SEAMS.panel, TerminalsInnerPanel)
  ctx.ui.defineSeam<{ route: string }>(TERMINAL_STATION_SEAMS.stage, TerminalStage)
  ctx.ui.defineSeam<NewTerminalMenuProps>(TERMINAL_STATION_SEAMS.newMenu, DefaultNewTerminalMenu)
  ctx.shell.registerRailItem({
    id: "terminals",
    label: t(NS, "title"),
    i18nNs: NS,
    section: "primary",
    order: 40,
    icon: ({ active }) => <RailTerminalGlyph active={active} />,
    panel: () => <Seam id={TERMINAL_STATION_SEAMS.panel} />,
  })
  ctx.ui.contribute<StageViewEntry>(STAGE_VIEWS, {
    id: "terminal-station",
    match: (route) => route.startsWith(TERMINAL_ROUTE_PREFIX),
    render: (route) => <Seam<{ route: string }> id={TERMINAL_STATION_SEAMS.stage} props={{ route }} />,
  })
  ctx.ui.contribute<FileNodeActionEntry>(FILE_NODE_ACTIONS, {
    id: "terminal-station.open-here",
    order: 40,
    label: t(NS, "action.openHere"),
    icon: SquareTerminalIcon,
    run: (target) => {
      const dir = target.isFolder ? target.path : parentOf(target.path)
      const base = target.root.displayPath.replace(/[\\/]+$/, "")
      const sep = base.includes("\\") ? "\\" : "/"
      const cwd = [base, ...dir.split("/").filter(Boolean)].join(sep) || (sep === "/" ? "/" : base)
      const machine = target.root.machine
      const machineName =
        target.root.machineName ??
        (machine && machine !== "local"
          ? ctx.machines.find(machine)?.name
          : undefined)
      const created = ctx.terminalSessions.create("", {
        root: target.root.id,
        dir,
        cwd,
        machine,
        machineName,
      })
      ctx.shell.navigate(terminalRoute(created.id))
      ctx.shell.record("terminal", `在 ${cwd} 打开终端`)
    },
  })
  // 终端没了（关掉 / 插件换掉）：从分屏里拿掉。
  ctx.effect(
    () =>
      ctx.terminalSessions.subscribe(() => pruneSplits(new Set(ctx.terminalSessions.list().map((session) => session.id)))),
    "terminal-station.prune-splits"
  )
}
