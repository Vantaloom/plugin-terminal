// 终端工作台的分屏树与侧边栏文件夹组织状态（二维自定义分屏 + 可多层嵌套的终端文件夹 + 手动排序权重）。

import * as React from "react"

import { useUiState } from "@vantaloom/plugin-sdk/plugins/settings/api"
import {
  decodeSplit,
  buildRowSplitTree,
  listSplitSessionIds,
  pruneSplitTree,
  removeSessionsFromTree,
  type SplitSide,
  type SplitTreeNode,
  splitTreeAtLeaf,
  swapAdjacentSplitLeaves,
  updateSplitBranchRatio,
} from "../split-tree"

import {
  decodeTerminalOrg,
  TERMINAL_STATION_UI_STATE,
  type TerminalFolder,
  type TerminalItemPlacement,
  type TerminalOrgSnapshot,
  TERMINALS_ORG_KEY,
} from "./ui-state"

import { currentOrg, setTerminalItemPlacement } from "./org-state"

export type { TerminalFolder, TerminalItemPlacement, TerminalOrgSnapshot }
export { attachTerminalOrgState, deleteTerminalFolder, setTerminalItemPlacement, upsertTerminalFolder } from "./org-state"

export interface TerminalSplit {
  id: string
  root: SplitTreeNode
  members: readonly string[]
}

export const SPLIT_MAX = 6

let splits: readonly TerminalSplit[] = []
const splitListeners = new Set<() => void>()
let counter = 0

function normalizeSplit(id: string, root: SplitTreeNode | null): TerminalSplit | null {
  const members = listSplitSessionIds(root)
  if (!root || members.length < 2) return null
  return { id, root, members }
}

let saveSplits: (() => void) | undefined

export function attachSplits(handle: import("@vantaloom/plugin-sdk/plugins/settings/contract").UiStateHandle) {
  let last: unknown
  const restore = () => {
    const raw = handle.synced() ? handle.get("splits") : undefined
    if (last === raw) return
    last = raw
    setSplits(Array.isArray(raw) ? raw.flatMap(entry => typeof entry?.id === "string" ?
      [normalizeSplit(entry.id, decodeSplit(entry.root))] : []) : [], false)
  }
  restore()
  const unsubscribe = handle.subscribe(restore)
  saveSplits = () => {
    const rows = splits.map(({ id, root }) => ({ id, root }))
    void handle.update("splits", () => rows)
  }
  return () => {
    unsubscribe()
    saveSplits = undefined
    setSplits([], false)
  }
}

function setSplits(next: ReadonlyArray<TerminalSplit | null>, save = true): void {
  splits = next.filter((s): s is TerminalSplit => Boolean(s && s.members.length >= 2))
  if (save) saveSplits?.()
  for (const listener of splitListeners) listener()
}

function subscribeSplits(listener: () => void): () => void {
  splitListeners.add(listener)
  return () => {
    splitListeners.delete(listener)
  }
}

export function useSplits(): readonly TerminalSplit[] {
  return React.useSyncExternalStore(subscribeSplits, () => splits, () => splits)
}

/** 在 anchorId 的指定方位（默认右侧）拼入一个或多个终端形成二维分屏。 */
export function splitWithSessions(
  anchorId: string,
  addedIds: readonly string[],
  side: SplitSide = "right"
): void {
  const cleanAdded = addedIds.filter((id) => id && id !== anchorId)
  if (cleanAdded.length === 0) return

  const anchorSplit = splits.find((s) => s.members.includes(anchorId))
  const addedSet = new Set(cleanAdded)

  // 先从其他分屏组中摘除被拖过来的终端（若原分屏组与目标就是同一组，交给 splitTreeAtLeaf 内部重排）
  const others = splits
    .filter((s) => s !== anchorSplit)
    .map((s) => normalizeSplit(s.id, removeSessionsFromTree(s.root, addedSet)))

  if (!anchorSplit) {
    const baseRoot: SplitTreeNode = { kind: "leaf", sessionId: anchorId }
    const nextRoot = splitTreeAtLeaf(baseRoot, anchorId, cleanAdded, side, SPLIT_MAX)
    const created = normalizeSplit(`split-${Date.now()}-${++counter}`, nextRoot)
    // 新建分屏组时继承 anchor 原本所在的文件夹与排序权重
    if (created) {
      const anchorPlace = currentOrg().placements[anchorId]
      if (anchorPlace) {
        setTerminalItemPlacement(`split:${created.id}`, anchorPlace)
      }
    }
    setSplits([...others, created])
    return
  }

  const nextRoot = splitTreeAtLeaf(anchorSplit.root, anchorId, cleanAdded, side, SPLIT_MAX)
  setSplits([...others, normalizeSplit(anchorSplit.id, nextRoot)])
}

export function addToSplit(
  anchorId: string,
  addedId: string,
  side: SplitSide = "right"
): void {
  splitWithSessions(anchorId, [addedId], side)
}

export function leaveSplit(terminalId: string): void {
  const removeSet = new Set([terminalId])
  setSplits(splits.map((s) => normalizeSplit(s.id, removeSessionsFromTree(s.root, removeSet))))
}

export function cancelSplit(splitId: string): void {
  setSplits(splits.filter((s) => s.id !== splitId))
}

export function moveInSplit(terminalId: string, direction: -1 | 1): void {
  setSplits(
    splits.map((s) =>
      s.members.includes(terminalId)
        ? normalizeSplit(s.id, swapAdjacentSplitLeaves(s.root, terminalId, direction))
        : s
    )
  )
}

export function setSplitBranchRatio(splitId: string, branchId: string, ratio: number): void {
  setSplits(
    splits.map((s) =>
      s.id === splitId
        ? normalizeSplit(s.id, updateSplitBranchRatio(s.root, branchId, ratio))
        : s
    )
  )
}

export function resetSplitEven(splitId: string): void {
  setSplits(
    splits.map((s) =>
      s.id === splitId ? normalizeSplit(s.id, buildRowSplitTree(s.members)) : s
    )
  )
}

export function pruneSplits(alive: ReadonlySet<string>): void {
  if (splits.every((s) => s.members.every((id) => alive.has(id)))) return
  setSplits(splits.map((s) => normalizeSplit(s.id, pruneSplitTree(s.root, alive))))
}

export function clearSplits(): void {
  if (splits.length === 0) return
  setSplits([])
}

/** 组件里读文件夹与归属（后端界面状态 builtin.terminal-station / org）。 */
export function useTerminalOrg(): TerminalOrgSnapshot {
  return useUiState(TERMINAL_STATION_UI_STATE, TERMINALS_ORG_KEY, decodeTerminalOrg)[0]
}
