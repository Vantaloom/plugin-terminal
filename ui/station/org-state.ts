// 左轨「终端」的文件夹（可多层）与每个终端 / 分屏组放在哪、手动排序：后端界面状态 builtin.terminal-station / org（L73）。
// 插件启用时接上这个命名空间的句柄（index.tsx 的 attachTerminalOrgState），这里的函数经它读写：先改界面，
// 再按后端的值重算写后端（失败退回并弹错）。组件里读用 store.ts 的 useTerminalOrg。不依赖 React，单测见 org-state.test.ts。

import type { UiStateHandle } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import {
  decodeTerminalOrg,
  type TerminalFolder,
  type TerminalItemPlacement,
  type TerminalOrgSnapshot,
  TERMINALS_ORG_KEY,
} from "./ui-state"
/* -------------------------------------------------------------------------- */
/* 终端侧边栏文件夹（支持多层嵌套）与条目归属：后端界面状态 builtin.terminal-station / org（L73）   */
/* -------------------------------------------------------------------------- */

// 插件启用时接上这个命名空间的句柄（index.tsx），下面这些不在组件里的函数经它读写。
let orgState: UiStateHandle | null = null
let orgRaw: unknown = undefined
let orgDecoded: TerminalOrgSnapshot = decodeTerminalOrg(undefined)

export function attachTerminalOrgState(handle: UiStateHandle): () => void {
  orgState = handle
  return () => {
    if (orgState === handle) orgState = null
  }
}

function orgHandle(): UiStateHandle {
  if (!orgState) throw new Error("terminal-station: org state is not attached (plugin not applied)")
  return orgState
}

/** 眼前的文件夹与归属（含还没写完的改动）。 */
export function currentOrg(): TerminalOrgSnapshot {
  const raw = orgHandle().get(TERMINALS_ORG_KEY)
  if (raw !== orgRaw) {
    orgRaw = raw
    orgDecoded = decodeTerminalOrg(raw)
  }
  return orgDecoded
}

/** 改文件夹 / 归属：先改界面，再按后端的值重算写后端（失败退回并弹错）。 */
function updateOrg(change: (cur: TerminalOrgSnapshot) => TerminalOrgSnapshot): void {
  void orgHandle().update(TERMINALS_ORG_KEY, (raw) => {
    const next = change(decodeTerminalOrg(raw))
    return { folders: [...next.folders], placements: { ...next.placements } }
  })
}


function wouldCreateCycle(
  folders: readonly TerminalFolder[],
  folderId: string,
  candidateParentId: string
): boolean {
  if (!candidateParentId) return false
  if (candidateParentId === folderId) return true
  const byId = new Map(folders.map((f) => [f.id, f.parentFolderId ?? ""]))
  if (!byId.has(candidateParentId)) return true
  const visited = new Set<string>()
  let cur = candidateParentId
  while (cur) {
    if (cur === folderId || visited.has(cur)) return true
    visited.add(cur)
    cur = byId.get(cur) ?? ""
  }
  return false
}

/** 新建或改一个文件夹（名字、上级、排序）；给回改好的文件夹（按眼前的值算，写后端时按后端的值重算）。 */
export function upsertTerminalFolder(
  name: string,
  id?: string,
  options?: { parentFolderId?: string; sortOrder?: number }
): TerminalFolder {
  const fid = id ?? `tf-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`
  const cleanName = name.trim() || "新建文件夹"
  const build = (org: TerminalOrgSnapshot): TerminalFolder => {
    const existing = org.folders.find((f) => f.id === fid)
    let nextParent = existing?.parentFolderId
    if (options?.parentFolderId !== undefined) {
      const cand = options.parentFolderId.trim()
      if (!wouldCreateCycle(org.folders, fid, cand)) {
        nextParent = cand || undefined
      }
    }
    const nextSort =
      options?.sortOrder !== undefined
        ? options.sortOrder
        : existing?.sortOrder ?? (org.folders.length + 1) * 1000
    return { id: fid, name: cleanName, parentFolderId: nextParent, sortOrder: nextSort }
  }
  updateOrg((org) => {
    const folder = build(org)
    const nextFolders = org.folders.some((f) => f.id === fid)
      ? org.folders.map((f) => (f.id === fid ? folder : f))
      : [...org.folders, folder]
    nextFolders.sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0))
    return { folders: nextFolders, placements: org.placements }
  })
  return build(currentOrg())
}

/** 删一个文件夹：里面的子文件夹升一级，放在里面的终端回到外面。 */
export function deleteTerminalFolder(folderId: string): void {
  updateOrg((org) => {
    const doomed = org.folders.find((f) => f.id === folderId)
    const promotedParent = doomed?.parentFolderId
    const nextFolders = org.folders
      .filter((f) => f.id !== folderId)
      .map((f) => (f.parentFolderId === folderId ? { ...f, parentFolderId: promotedParent } : f))
    const nextPlacements: Record<string, TerminalItemPlacement> = {}
    for (const [k, v] of Object.entries(org.placements)) {
      nextPlacements[k] = v.folderId === folderId ? { ...v, folderId: undefined } : v
    }
    return { folders: nextFolders, placements: nextPlacements }
  })
}

/** 一个终端 / 分屏组（`split:<id>`）放进哪个文件夹、排第几。 */
export function setTerminalItemPlacement(
  itemKey: string,
  patch: Partial<TerminalItemPlacement>
): void {
  updateOrg((org) => {
    const prev = org.placements[itemKey] ?? {}
    const next: TerminalItemPlacement = {
      folderId:
        patch.folderId !== undefined ? patch.folderId || undefined : prev.folderId,
      sortOrder: patch.sortOrder !== undefined ? patch.sortOrder : prev.sortOrder,
    }
    return { folders: org.folders, placements: { ...org.placements, [itemKey]: next } }
  })
}