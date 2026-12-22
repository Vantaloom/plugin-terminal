// 左轨「终端」的界面状态存在后端界面状态 builtin.terminal-station（L73），跟着用户走：
//   · view：「…」视图（排序、筛选、外观）；
//   · org：用户建的文件夹（可多层）与每个终端 / 分屏组放在哪、手动排序。
// 以前在本机 localStorage，连上后端时迁一次。纯模块。

import { definedEntries, parseLegacyJson, type UiStateBinding } from "@vantaloom/plugin-sdk/plugins/settings/contract"

export const TERMINALS_VIEW_KEY = "view"
export const TERMINALS_ORG_KEY = "org"

const LEGACY_VIEW = "vtl.v3.terminals.view"
const LEGACY_ORG = "vtl.v3.terminals.org"

export interface TerminalFolder {
  id: string
  name: string
  parentFolderId?: string
  sortOrder?: number
}

export interface TerminalItemPlacement {
  folderId?: string
  sortOrder?: number
}

export interface TerminalOrgSnapshot {
  folders: readonly TerminalFolder[]
  placements: Readonly<Record<string, TerminalItemPlacement>>
}

export const EMPTY_TERMINAL_ORG: TerminalOrgSnapshot = Object.freeze({
  folders: Object.freeze([]),
  placements: Object.freeze({}),
})

/** 存的值 → 文件夹与归属；形状不对的条目丢掉。 */
export function decodeTerminalOrg(raw: unknown): TerminalOrgSnapshot {
  if (!raw || typeof raw !== "object") return EMPTY_TERMINAL_ORG
  const parsed = raw as { folders?: unknown; placements?: unknown }
  const folders = Array.isArray(parsed.folders)
    ? parsed.folders.filter(
        (f): f is TerminalFolder => Boolean(f && typeof f === "object" && typeof f.id === "string" && typeof f.name === "string")
      )
    : []
  const placements: Record<string, TerminalItemPlacement> = {}
  if (parsed.placements && typeof parsed.placements === "object") {
    for (const [key, value] of Object.entries(parsed.placements as Record<string, unknown>)) {
      if (!value || typeof value !== "object") continue
      const v = value as Record<string, unknown>
      placements[key] = {
        folderId: typeof v.folderId === "string" ? v.folderId : undefined,
        sortOrder: typeof v.sortOrder === "number" ? v.sortOrder : undefined,
      }
    }
  }
  return Object.freeze({ folders: Object.freeze(folders), placements: Object.freeze(placements) })
}

export const TERMINAL_STATION_UI_STATE: UiStateBinding = {
  namespace: "builtin.terminal-station",
  legacy: {
    keys: [LEGACY_VIEW, LEGACY_ORG],
    read: (get) => {
      const org = parseLegacyJson(get(LEGACY_ORG))
      return definedEntries({
        [TERMINALS_VIEW_KEY]: parseLegacyJson(get(LEGACY_VIEW)),
        [TERMINALS_ORG_KEY]: org === undefined ? undefined : decodeTerminalOrg(org),
      })
    },
  },
}
