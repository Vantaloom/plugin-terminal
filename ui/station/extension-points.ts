// 左轨「终端」（builtin.terminal-station）对插件开放的扩展点。
// · 缝：内侧栏的整块面板、主画布的整块终端页、「新建终端」下拉菜单的内容（ctx.ui.wrap / override 换掉，停用即还原）。
//   新建菜单默认列本机能用的终端（PowerShell 7 / 命令提示符 / Git Bash / zsh…）；多机互联把它换成「选机器 ▸ 那台的终端」。
// id 一律从这里引用——拼错的 id 不会报编译错误，只会让那个扩展静默失效。

import type { TerminalCreateOptions } from "../sessions/api"

export const TERMINAL_STATION_SEAMS = {
  /** 左轨「终端」的内侧栏面板。props: 无 */
  panel: "terminal-station.panel",
  /** 主画布的终端页（一个终端，或一组分屏）。props: { route: string } */
  stage: "terminal-station.stage",
  /**
   * 「新建终端」下拉菜单（左栏标题行的加号、分屏里的「新终端」子菜单）的内容：一项项 DropdownMenuItem（可以有子菜单），
   * 选了调 open(…) 开一个。props: NewTerminalMenuProps
   */
  newMenu: "terminal-station.new-menu",
} as const

export interface NewTerminalMenuProps {
  /** 开一个终端（选了哪个终端 / 哪台机器写在 options 里）。 */
  open: (options: TerminalCreateOptions) => void
}
