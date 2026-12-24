// 二维递归分屏树（纯数据结构与几何变换函数，无任何 plugins/* 依赖，零模块级单例状态）。

import type { RectBox } from "@vantaloom/plugin-sdk/shared/workbench-drag"

export type SplitSide = "left" | "right" | "top" | "bottom"
export type SplitDirection = "row" | "col"

export type SplitTreeNode =
  | {
      kind: "leaf"
      sessionId: string
    }
  | {
      kind: "branch"
      id: string
      /** "row" = 左右并排；"col" = 上下叠排。 */
      direction: SplitDirection
      /** first 子树占的百分比比例（0.15 ~ 0.85）。 */
      ratio: number
      first: SplitTreeNode
      second: SplitTreeNode
    }

/** 分屏来自持久化记录，限制深度并丢弃失效分支。 */
export function decodeSplit(raw: unknown, depth = 0): SplitTreeNode | null {
  if (depth > 12 || !raw || typeof raw !== "object") return null
  const node = raw as SplitTreeNode
  if (node.kind === "leaf") return typeof node.sessionId === "string" ? { kind: "leaf", sessionId: node.sessionId } : null
  if (node.kind !== "branch" || typeof node.id !== "string") return null
  const first = decodeSplit(node.first, depth + 1)
  const second = decodeSplit(node.second, depth + 1)
  if (!first || !second) return first ?? second
  return { kind: "branch", id: node.id, first, second, direction: node.direction === "col" ? "col" : "row",
    ratio: node.ratio >= 0.15 && node.ratio <= 0.85 ? node.ratio : 0.5 }
}

let branchSeq = 0
function nextBranchId(): string {
  branchSeq += 1
  return `sb-${Date.now()}-${branchSeq}`
}

/** 按树的中序遍历返回所有叶子 sessionId（无重复）。 */
export function listSplitSessionIds(node: SplitTreeNode | null | undefined): string[] {
  if (!node) return []
  const out: string[] = []
  const seen = new Set<string>()
  const walk = (n: SplitTreeNode) => {
    if (n.kind === "leaf") {
      if (!seen.has(n.sessionId)) {
        seen.add(n.sessionId)
        out.push(n.sessionId)
      }
      return
    }
    walk(n.first)
    walk(n.second)
  }
  walk(node)
  return out
}

/** 把一组线性并排的 ID 与比例构造为从左到右的分屏树。 */
export function buildRowSplitTree(
  members: readonly string[],
  sizes?: readonly number[]
): SplitTreeNode | null {
  if (members.length === 0) return null
  if (members.length === 1) return { kind: "leaf", sessionId: members[0]! }
  const weights =
    sizes && sizes.length === members.length
      ? sizes.map((s) => Math.max(1, s))
      : members.map(() => 1)

  const buildSlice = (start: number, end: number): SplitTreeNode => {
    if (end - start === 1) {
      return { kind: "leaf", sessionId: members[start]! }
    }
    const firstWeight = weights[start]!
    let restWeight = 0
    for (let i = start + 1; i < end; i++) restWeight += weights[i]!
    const ratio = Math.min(0.85, Math.max(0.15, firstWeight / Math.max(1, firstWeight + restWeight)))
    return {
      kind: "branch",
      id: nextBranchId(),
      direction: "row",
      ratio,
      first: { kind: "leaf", sessionId: members[start]! },
      second: buildSlice(start + 1, end),
    }
  }
  return buildSlice(0, members.length)
}

/** 从分屏树中移除指定的一个或多个叶子；若某分支只剩一侧则自动折叠为该侧子树。 */
export function removeSessionsFromTree(
  node: SplitTreeNode | null,
  removeIds: ReadonlySet<string>
): SplitTreeNode | null {
  if (!node) return null
  if (node.kind === "leaf") {
    return removeIds.has(node.sessionId) ? null : node
  }
  const first = removeSessionsFromTree(node.first, removeIds)
  const second = removeSessionsFromTree(node.second, removeIds)
  if (!first && !second) return null
  if (!first) return second
  if (!second) return first
  if (first === node.first && second === node.second) return node
  return { ...node, first, second }
}

/** 仅保留 `aliveIds` 中仍然存活的叶子。 */
export function pruneSplitTree(
  node: SplitTreeNode | null,
  aliveIds: ReadonlySet<string>
): SplitTreeNode | null {
  if (!node) return null
  if (node.kind === "leaf") {
    return aliveIds.has(node.sessionId) ? node : null
  }
  const first = pruneSplitTree(node.first, aliveIds)
  const second = pruneSplitTree(node.second, aliveIds)
  if (!first && !second) return null
  if (!first) return second
  if (!second) return first
  if (first === node.first && second === node.second) return node
  return { ...node, first, second }
}

/**
 * 在目标叶子 `targetSessionId` 的指定方位（left / right / top / bottom）插入 `addedSessionIds` 形成二维自定义分屏。
 * 若 `addedSessionIds` 原本已在同一棵树的其他位置，会先从原位摘出再拼到新方位（支持分屏内拖拽重排布局）。
 */
export function splitTreeAtLeaf(
  root: SplitTreeNode,
  targetSessionId: string,
  addedSessionIds: readonly string[],
  side: SplitSide,
  maxLeaves = 6
): SplitTreeNode {
  const cleanAdded = addedSessionIds.filter((id) => id && id !== targetSessionId)
  if (cleanAdded.length === 0) return root

  const existingIds = listSplitSessionIds(root)
  if (!existingIds.includes(targetSessionId)) return root

  const newlyIntroduced = cleanAdded.filter((id) => !existingIds.includes(id))
  if (existingIds.length + newlyIntroduced.length > maxLeaves) {
    return root
  }

  const detached = removeSessionsFromTree(root, new Set(cleanAdded))
  if (!detached) return root

  const direction: SplitDirection = side === "left" || side === "right" ? "row" : "col"
  const addedTree =
    direction === "row"
      ? buildRowSplitTree(cleanAdded)!
      : cleanAdded.reduce<SplitTreeNode | null>((acc, id) => {
          const leaf: SplitTreeNode = { kind: "leaf", sessionId: id }
          return acc
            ? {
                kind: "branch",
                id: nextBranchId(),
                direction: "col",
                ratio: 0.5,
                first: acc,
                second: leaf,
              }
            : leaf
        }, null)!

  const replace = (n: SplitTreeNode): SplitTreeNode => {
    if (n.kind === "leaf") {
      if (n.sessionId !== targetSessionId) return n
      const putFirst = side === "left" || side === "top"
      return {
        kind: "branch",
        id: nextBranchId(),
        direction,
        ratio: 0.5,
        first: putFirst ? addedTree : n,
        second: putFirst ? n : addedTree,
      }
    }
    const first = replace(n.first)
    const second = replace(n.second)
    if (first === n.first && second === n.second) return n
    return { ...n, first, second }
  }

  return replace(detached)
}

/** 更新某个分屏分支节点的分割比例（限制在 0.15 ~ 0.85）。 */
export function updateSplitBranchRatio(
  node: SplitTreeNode,
  branchId: string,
  ratio: number
): SplitTreeNode {
  if (node.kind === "leaf") return node
  const clamped = Math.min(0.85, Math.max(0.15, ratio))
  if (node.id === branchId) {
    return { ...node, ratio: clamped }
  }
  const first = updateSplitBranchRatio(node.first, branchId, clamped)
  const second = updateSplitBranchRatio(node.second, branchId, clamped)
  if (first === node.first && second === node.second) return node
  return { ...node, first, second }
}

/** 在分屏树中将 `sessionId` 与前一个（-1）或后一个（1）叶子交换位置。 */
export function swapAdjacentSplitLeaves(
  node: SplitTreeNode,
  sessionId: string,
  direction: -1 | 1
): SplitTreeNode {
  const ids = listSplitSessionIds(node)
  const idx = ids.indexOf(sessionId)
  const targetIdx = idx + direction
  if (idx < 0 || targetIdx < 0 || targetIdx >= ids.length) return node
  const a = ids[idx]!
  const b = ids[targetIdx]!
  const swap = (n: SplitTreeNode): SplitTreeNode => {
    if (n.kind === "leaf") {
      if (n.sessionId === a) return { kind: "leaf", sessionId: b }
      if (n.sessionId === b) return { kind: "leaf", sessionId: a }
      return n
    }
    return { ...n, first: swap(n.first), second: swap(n.second) }
  }
  return swap(node)
}

/** 按对角线四分区判定指针落在矩形的左 / 右 / 上 / 下哪一侧。 */
export function computeQuadrantSplitSide(
  clientX: number,
  clientY: number,
  paneRect: RectBox
): SplitSide {
  const nx = Math.min(1, Math.max(0, (clientX - paneRect.left) / Math.max(1, paneRect.width)))
  const ny = Math.min(1, Math.max(0, (clientY - paneRect.top) / Math.max(1, paneRect.height)))
  const dLeft = nx
  const dRight = 1 - nx
  const dTop = ny
  const dBottom = 1 - ny
  const min = Math.min(dLeft, dRight, dTop, dBottom)
  if (min === dLeft) return "left"
  if (min === dRight) return "right"
  if (min === dTop) return "top"
  return "bottom"
}

/** 计算矩形在给定分屏方向上的半幅预览框几何矩形。 */
export function computeSplitPreviewRect(paneRect: RectBox, side: SplitSide): RectBox {
  switch (side) {
    case "left":
      return {
        left: paneRect.left,
        top: paneRect.top,
        width: Math.round(paneRect.width / 2),
        height: paneRect.height,
      }
    case "right": {
      const half = Math.round(paneRect.width / 2)
      return {
        left: paneRect.left + (paneRect.width - half),
        top: paneRect.top,
        width: half,
        height: paneRect.height,
      }
    }
    case "top":
      return {
        left: paneRect.left,
        top: paneRect.top,
        width: paneRect.width,
        height: Math.round(paneRect.height / 2),
      }
    case "bottom": {
      const half = Math.round(paneRect.height / 2)
      return {
        left: paneRect.left,
        top: paneRect.top + (paneRect.height - half),
        width: paneRect.width,
        height: half,
      }
    }
  }
}
