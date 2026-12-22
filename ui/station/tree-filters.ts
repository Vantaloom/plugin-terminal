import * as React from "react"
import {
  ArrowDownAZIcon,
  CircleStopIcon,
  ClockArrowDownIcon,
  GripVerticalIcon,
  PlayIcon,
} from "lucide-react"

import type { ViewConfig, ViewState } from "@vantaloom/plugin-sdk/plugins/sidebar/api"
import type { TerminalSession } from "../sessions/api"
import { isAgentTerminal, isLive, terminalName } from "../sessions/contract"
import { compareText } from "@vantaloom/plugin-sdk/shared/collate"
import type { TFunction } from "@vantaloom/plugin-sdk/shared/i18n"

import type { TerminalSplit } from "./store"
import {
  TERMINAL_STATION_UI_STATE,
  type TerminalFolder,
  type TerminalItemPlacement,
  type TerminalOrgSnapshot,
  TERMINALS_VIEW_KEY,
} from "./ui-state"

/** 固定的文件夹「智能体终端」（L62）：全部智能体终端（属于会话的）都在里面，用户终端在外面。不能改名、删、拖。 */
export const AGENT_TERMINALS_FOLDER_ID = "agent-terminals"

export interface TopLevelUnit {
  key: string
  sortOrder?: number
  running: boolean
  folderId: string
  kind: "single" | "split"
  session?: TerminalSession
  split?: TerminalSplit
  members?: TerminalSession[]
}

export function buildTerminalViewConfig(tFn: TFunction): ViewConfig {
  return {
    state: { binding: TERMINAL_STATION_UI_STATE, key: TERMINALS_VIEW_KEY },
    defaults: {
      sort: "recent",
      filters: { status: [] },
      appearance: { conversation: true, cwd: true },
      revealChildren: true,
    },
    sortOptions: {
      recent: { label: tFn("sort.recent"), icon: ClockArrowDownIcon },
      name: { label: tFn("sort.name"), icon: ArrowDownAZIcon },
      manual: { label: tFn("sort.manual"), icon: GripVerticalIcon },
    },
    filterCategories: [
      {
        key: "status",
        label: tFn("sort.status"),
        icon: PlayIcon,
        options: [
          {
            value: "running",
            label: tFn("state.running"),
            leading: React.createElement(PlayIcon, { className: "text-success-ink" }),
          },
          {
            value: "ended",
            label: tFn("state.exited"),
            leading: React.createElement(CircleStopIcon, { className: "text-muted-foreground" }),
          },
        ],
      },
    ],
    visibilityItems: [
      { key: "conversation", label: tFn("field.conversation") },
      { key: "cwd", label: tFn("field.cwd") },
    ],
  }
}

export function passesTerminalFilters(
  session: TerminalSession,
  filters: ViewState["filters"],
  showConversationTerminals: boolean
): boolean {
  if (!showConversationTerminals && isAgentTerminal(session)) {
    return false
  }
  const status = filters.status ?? []
  return status.length === 0 || status.includes(isLive(session.status) ? "running" : "ended")
}

export function baseName(path: string): string {
  return path.split(/[\\/]/).filter(Boolean).pop() ?? path
}

export function resolveSafeTerminalFolderParents(folders: readonly TerminalFolder[]): Map<string, string> {
  const byId = new Map(folders.map((f) => [f.id, f]))
  const safe = new Map<string, string>()
  for (const f of folders) {
    const raw = f.parentFolderId ?? ""
    if (!raw || !byId.has(raw) || raw === f.id) {
      safe.set(f.id, "")
      continue
    }
    const visited = new Set<string>([f.id])
    let cur: string | undefined = raw
    let cycle = false
    while (cur) {
      if (visited.has(cur)) {
        cycle = true
        break
      }
      visited.add(cur)
      cur = byId.get(cur)?.parentFolderId
    }
    safe.set(f.id, cycle ? "" : raw)
  }
  return safe
}

export function assembleTopLevelUnits(params: {
  filteredTerminals: readonly TerminalSession[]
  splits: readonly TerminalSplit[]
  placements: TerminalOrgSnapshot["placements"]
  validFolderIds: ReadonlySet<string>
  sort: string
}): TopLevelUnit[] {
  const { filteredTerminals, splits, placements, validFolderIds, sort } = params
  const base =
    sort === "name"
      ? [...filteredTerminals].sort((a, b) => compareText(terminalName(a), terminalName(b)))
      : [...filteredTerminals].reverse()

  const list: TopLevelUnit[] = []
  const emittedSplits = new Set<string>()
  // 智能体终端（分屏组：成员全是智能体终端）一律在「智能体终端」里，用户文件夹的摆放只管用户终端；排序权重照用。
  const folderOf = (members: readonly TerminalSession[], placement: TerminalItemPlacement | undefined) => {
    if (members.length > 0 && members.every(isAgentTerminal)) return AGENT_TERMINALS_FOLDER_ID
    const fid = placement?.folderId
    return fid && validFolderIds.has(fid) ? fid : ""
  }

  for (const session of base) {
    const split = splits.find((item) => item.members.includes(session.id))
    if (!split) {
      const place = placements[session.id]
      const fid = folderOf([session], place)
      list.push({
        key: session.id,
        sortOrder: place?.sortOrder,
        running: isLive(session.status),
        folderId: fid,
        kind: "single",
        session,
      })
      continue
    }
    if (emittedSplits.has(split.id)) continue
    emittedSplits.add(split.id)
    const members = split.members
      .map((id) => filteredTerminals.find((item) => item.id === id))
      .filter((item): item is TerminalSession => Boolean(item))
    if (members.length <= 1) {
      const place = placements[session.id]
      const fid = folderOf([session], place)
      list.push({
        key: session.id,
        sortOrder: place?.sortOrder,
        running: isLive(session.status),
        folderId: fid,
        kind: "single",
        session,
      })
      continue
    }
    const splitKey = `split:${split.id}`
    const place = placements[splitKey] ?? placements[members[0]!.id]
    const fid = folderOf(members, place)
    list.push({
      key: splitKey,
      sortOrder: place?.sortOrder,
      running: members.some((m) => isLive(m.status)),
      folderId: fid,
      kind: "split",
      split,
      members,
    })
  }

  if (sort === "manual") {
    list.sort((a, b) => {
      const aHas = typeof a.sortOrder === "number" && a.sortOrder > 0
      const bHas = typeof b.sortOrder === "number" && b.sortOrder > 0
      if (aHas && bHas) return a.sortOrder! - b.sortOrder!
      if (aHas) return -1
      if (bHas) return 1
      return 0
    })
  }
  return list
}
