// 「新建终端」菜单：一个加号按钮点开的下拉（左栏标题行），和分屏里「新终端」的子菜单——内容都是缝 newMenu。
// 默认内容：能用的终端，一项一种（不问开在哪：自己 cd 过去）。只列本机和可访问的远端。

import * as React from "react"
import { CircleAlertIcon, Settings2Icon, PlusIcon, SquareTerminalIcon } from "lucide-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@vantaloom/ui/components/dropdown-menu"
import { Seam, useWorkbench } from "@vantaloom/workbench-kernel"

import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import { HeaderIconButton, useFlyoutRetain } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import { type Machine, MachineMenuLabel, useMachineConnectPage, useMachines } from "@vantaloom/plugin-sdk/plugins/shell/api"
import { useMachineShells } from "../sessions/api"
import { Hint } from "@vantaloom/plugin-sdk/shared/hint"
import { MENU_CONTENT_CLASS, MenuValue } from "@vantaloom/plugin-sdk/shared/menu"

import { type NewTerminalMenuProps, TERMINAL_STATION_SEAMS } from "./extension-points"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

/** 缝 newMenu 的默认实现。 */
export function DefaultNewTerminalMenu({ open }: NewTerminalMenuProps) {
  const machines = useMachines().filter((machine) => machine.isSelf || machine.online)
  const multiMachine = useMachineConnectPage() !== undefined
  if (!multiMachine) return <ShellItems open={open} />
  return machines.map((machine) => (
    <DropdownMenuSub key={machine.id}>
      <Hint label={machine.role || undefined} side="left" sideOffset={8}>
        <DropdownMenuSubTrigger>
          <MachineMenuLabel machine={machine} />
        </DropdownMenuSubTrigger>
      </Hint>
      <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
        <ShellItems open={open} machine={machine.isSelf ? undefined : machine} />
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  ))
}

/** 一台机器能用的终端（Windows 上 PowerShell、命令提示符、Git Bash…，Mac / Linux 上 zsh、bash）；不给机器 = 本机。 */
function ShellItems({ open, machine }: NewTerminalMenuProps & { machine?: Machine }) {
  const _t = useT(NS)
  const { shells, error, retry } = useMachineShells(machine && { id: machine.id, os: machine.os })
  const target = machine ? { machine: machine.id, machineName: machine.name } : {}
  if (error) {
    return (
      <Hint label={error} side="right" sideOffset={8}>
        <DropdownMenuItem
          onSelect={(e) => {
            e.preventDefault()
            retry()
          }}
        >
          <CircleAlertIcon className="text-destructive" />
          <span className="min-w-0 flex-1 truncate">{_t("shells.failed")}</span>
          <MenuValue>{_t("action.retry")}</MenuValue>
        </DropdownMenuItem>
      </Hint>
    )
  }
  if (shells.length === 0) {
    return (
      <DropdownMenuItem onSelect={() => open(target)}>
        <SquareTerminalIcon />
        {_t("action.newTerminal")}
      </DropdownMenuItem>
    )
  }
  return (
    <>
      {shells.map((shell) => (
        <DropdownMenuItem key={shell.id} onSelect={() => open({ shell: shell.id, ...target })}>
          <SquareTerminalIcon />
          {shell.label}
        </DropdownMenuItem>
      ))}
    </>
  )
}

/** 左栏标题行的加号：点开新建菜单。 */
export function NewTerminalButton({ open }: NewTerminalMenuProps) {
  const _t = useT(NS)
  const retain = useFlyoutRetain()
  const ctx = useWorkbench()
  return (
    <>
    <HeaderIconButton label={_t("terminalSettings")} onClick={() => ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, "terminal-sessions")}>
      <Settings2Icon />
    </HeaderIconButton>
    <DropdownMenu onOpenChange={retain}>
      <DropdownMenuTrigger asChild>
        <HeaderIconButton label={_t("action.newTerminal")}>
          <PlusIcon />
        </HeaderIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className={MENU_CONTENT_CLASS}>
        <Seam<NewTerminalMenuProps> id={TERMINAL_STATION_SEAMS.newMenu} props={{ open }} />
      </DropdownMenuContent>
    </DropdownMenu>
    </>
  )
}

/** 分屏菜单里的「新终端 ▸」：子菜单就是新建菜单。 */
export function NewTerminalSub({ open, disabled }: NewTerminalMenuProps & { disabled?: boolean }) {
  const _t = useT(NS)
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger disabled={disabled}>
        <PlusIcon />
        {_t("action.newShort")}</DropdownMenuSubTrigger>
      <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
        <Seam<NewTerminalMenuProps> id={TERMINAL_STATION_SEAMS.newMenu} props={{ open }} />
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )
}
