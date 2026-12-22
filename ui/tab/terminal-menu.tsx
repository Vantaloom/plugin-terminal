// 终端顶栏最右边的「…」：旧版终端右边那一列按钮里不常用的，和旧版「更多操作」菜单里在工作台还有意义的项。
// 去掉了分屏、文件夹、上移下移（没有终端清单）和「文件」（侧边有专门的文件卡，故意不放两个一样的）。
// 照 ui-standards §11：左边图标、右边状态（开关 / 当前值 / 打勾），一项一行，不放副标题（解释放悬停提示）。

import * as React from "react"
import {
  ArrowDownToLineIcon,
  CopyIcon,
  CopyPlusIcon,
  GitCompareArrowsIcon,
  MouseIcon,
  PaletteIcon,
  PencilIcon,
  ScrollTextIcon,
  Settings2Icon,
  SquareDashedIcon,
  TextCursorIcon,
  TextSelectIcon,
  Trash2Icon,
  UndoIcon,
  UnfoldVerticalIcon,
} from "lucide-react"

import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
} from "@vantaloom/ui/components/dropdown-menu"
import { cn } from "@vantaloom/ui/lib/utils"

import { useWorkbench } from "@vantaloom/workbench-kernel"
import { SETTINGS_DIALOG_IDS, SETTINGS_EVENTS } from "@vantaloom/plugin-sdk/plugins/settings/extension-points"
import type { TerminalSession } from "../sessions/api"
import { Menu, MENU_CONTENT_CLASS, type MenuChoiceOption } from "@vantaloom/plugin-sdk/shared/menu"

import {
  CURSOR_STYLES,
  LINE_HEIGHTS,
  SCROLL_SPEED_OPTIONS,
  SCROLLBACK_OPTIONS,
  TERMINAL_BACKGROUNDS,
  type TerminalBackgroundId,
  type TerminalPrefs,
} from "./terminal-prefs"
import { useTerminalPrefs } from "./use-terminal-prefs"
import { useT, useTranslateLabel } from "@vantaloom/plugin-sdk/shared/i18n"
import { NS } from "./i18n"

/** 背景选项左边的小色块（跟随主题的那块用界面自己的底色）。 */
function swatch(background?: string, foreground?: string) {
  return function Swatch({ className }: { className?: string }) {
    return (
      <span
        aria-hidden
        className={cn(
          className,
          "grid place-items-center rounded-xs border border-border font-mono text-micro leading-none",
          !background && "bg-background text-foreground"
        )}
        style={background ? { background, color: foreground } : undefined}
      >
        {">"}
      </span>
    )
  }
}

const BACKGROUND_OPTIONS: MenuChoiceOption<TerminalBackgroundId>[] = TERMINAL_BACKGROUNDS.map((item) => ({
  value: item.id,
  label: item.label,
  icon: swatch(item.background, item.foreground),
}))

const numberOptions = (values: readonly number[], label: (value: number) => string): MenuChoiceOption[] =>
  values.map((value) => ({ value: String(value), label: label(value) }))

export interface TerminalMenuActions {
  rename: () => void
  resetName: () => void
  duplicate: () => void
  /** 打开「改动」标签；没有这种标签（插件停用）时不给。 */
  reviewChanges?: () => void
  copy: (text: string, what: string) => void
  close: () => void
}

export function TerminalMenuItems({
  session,
  prefs,
  actions,
}: {
  session: TerminalSession
  prefs: TerminalPrefs
  actions: TerminalMenuActions
}) {
  const _t = useT(NS)
  const ctx = useWorkbench()
  const tl = useTranslateLabel()
  const [, updateTerminalPrefs] = useTerminalPrefs()
  const backgroundOptions = React.useMemo(
    () => BACKGROUND_OPTIONS.map((item) => ({ ...item, label: tl(item.label) })),
    [tl]
  )
  const cursorStyles = React.useMemo(
    () => CURSOR_STYLES.map((item) => ({ ...item, label: tl(item.label) })),
    [tl]
  )
  return (
    <>
      <DropdownMenuItem onSelect={actions.rename}>
        <PencilIcon />
        {_t("action.renameEllipsis")}</DropdownMenuItem>
      {session.name ? (
        <DropdownMenuItem onSelect={actions.resetName}>
          <UndoIcon />
          {_t("action.restoreAutoName")}</DropdownMenuItem>
      ) : null}
      <DropdownMenuSeparator />
      <Menu.ChoiceSub
        icon={PaletteIcon}
        label={_t("settings.background")}
        options={backgroundOptions}
        value={prefs.background}
        defaultValue="theme"
        onChange={(background) => updateTerminalPrefs({ background })}
      />
      <DropdownMenuSub>
        <Menu.SubTrigger icon={Settings2Icon} label={_t("settings.title")} />
        <DropdownMenuSubContent className={MENU_CONTENT_CLASS}>
          <DropdownMenuItem onSelect={() => ctx.emit(SETTINGS_EVENTS.open, SETTINGS_DIALOG_IDS.extensions, "terminal-sessions", session.machine || "local")}>
            <Settings2Icon />
            {_t("settings.environment")}
          </DropdownMenuItem>
          <Menu.SectionLabel>{_t("settings.appearance")}</Menu.SectionLabel>
          <Menu.ChoiceSub
            icon={UnfoldVerticalIcon}
            label={_t("settings.lineHeight")}
            options={numberOptions(LINE_HEIGHTS, String)}
            value={String(prefs.lineHeight)}
            defaultValue="1.25"
            onChange={(value) => updateTerminalPrefs({ lineHeight: Number(value) })}
          />
          <Menu.SectionLabel>{_t("settings.cursor")}</Menu.SectionLabel>
          <Menu.ChoiceSub
            icon={TextCursorIcon}
            label={_t("settings.cursorStyle")}
            options={cursorStyles}
            value={prefs.cursorStyle}
            defaultValue="block"
            onChange={(cursorStyle) => updateTerminalPrefs({ cursorStyle })}
          />
          <Menu.SwitchItem
            icon={SquareDashedIcon}
            label={_t("settings.cursorBlink")}
            checked={prefs.cursorBlink}
            onCheckedChange={(cursorBlink) => updateTerminalPrefs({ cursorBlink })}
          />
          <Menu.SectionLabel>{_t("settings.interaction")}</Menu.SectionLabel>
          <Menu.SwitchItem
            icon={TextSelectIcon}
            label={_t("settings.copyOnSelect")}
            title={_t("settings.copyOnSelectDesc")}
            checked={prefs.copyOnSelect}
            onCheckedChange={(copyOnSelect) => updateTerminalPrefs({ copyOnSelect })}
          />
          <Menu.SwitchItem
            icon={ArrowDownToLineIcon}
            label={_t("settings.scrollOnInput")}
            title={_t("settings.scrollOnInputDesc")}
            checked={prefs.scrollOnInput}
            onCheckedChange={(scrollOnInput) => updateTerminalPrefs({ scrollOnInput })}
          />
          <Menu.ChoiceSub
            icon={MouseIcon}
            label={_t("settings.wheelSpeed")}
            options={numberOptions(SCROLL_SPEED_OPTIONS, (value) => `${value}x`)}
            value={String(prefs.scrollSpeed)}
            defaultValue="1"
            onChange={(value) => updateTerminalPrefs({ scrollSpeed: Number(value) })}
          />
          <Menu.SectionLabel>{_t("settings.advanced")}</Menu.SectionLabel>
          <Menu.ChoiceSub
            icon={ScrollTextIcon}
            label={_t("settings.scrollback")}
            title={_t("settings.scrollbackDesc")}
            options={numberOptions(SCROLLBACK_OPTIONS, (value) => `${value / 1000}k`)}
            value={String(prefs.scrollback)}
            defaultValue="5000"
            onChange={(value) => updateTerminalPrefs({ scrollback: Number(value) })}
          />
        </DropdownMenuSubContent>
      </DropdownMenuSub>
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={actions.duplicate}>
        <CopyPlusIcon />
        {_t("action.openDuplicate")}</DropdownMenuItem>
      {actions.reviewChanges ? (
        <DropdownMenuItem onSelect={actions.reviewChanges}>
          <GitCompareArrowsIcon />
          {_t("action.viewChanges")}</DropdownMenuItem>
      ) : null}
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={() => actions.copy(session.cwd, _t("info.cwd"))}>
        <CopyIcon />
        {_t("copy.cwd")}</DropdownMenuItem>
      {session.firstCommand ? (
        <DropdownMenuItem onSelect={() => actions.copy(session.firstCommand!, _t("info.firstCmd"))}>
          <CopyIcon />
          {_t("action.copyFirstCmd")}</DropdownMenuItem>
      ) : null}
      <DropdownMenuSeparator />
      <DropdownMenuItem variant="destructive" onSelect={actions.close}>
        <Trash2Icon />
        {_t("action.closeTerminal")}</DropdownMenuItem>
    </>
  )
}

