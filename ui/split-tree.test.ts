import assert from "node:assert/strict"
import test from "node:test"

import {
  buildRowSplitTree,
  computeQuadrantSplitSide,
  computeSplitPreviewRect,
  listSplitSessionIds,
  removeSessionsFromTree,
  splitTreeAtLeaf,
  swapAdjacentSplitLeaves,
  updateSplitBranchRatio,
} from "./split-tree"

test("splitTreeAtLeaf: builds 2D custom horizontal + vertical splits and re-docks existing panes", () => {
  let tree = buildRowSplitTree(["t-1", "t-2"])!
  assert.deepEqual(listSplitSessionIds(tree), ["t-1", "t-2"])

  // Split t-2 vertically with t-3 on the bottom
  tree = splitTreeAtLeaf(tree, "t-2", ["t-3"], "bottom")
  assert.equal(tree.kind, "branch")
  if (tree.kind === "branch") {
    assert.equal(tree.direction, "row")
    assert.equal(tree.second.kind, "branch")
    if (tree.second.kind === "branch") {
      assert.equal(tree.second.direction, "col")
    }
  }
  assert.deepEqual(listSplitSessionIds(tree), ["t-1", "t-2", "t-3"])

  // Re-dock t-3 to the left of t-1 without duplicating leaves
  tree = splitTreeAtLeaf(tree, "t-1", ["t-3"], "left")
  assert.deepEqual(listSplitSessionIds(tree), ["t-3", "t-1", "t-2"])
})

test("removeSessionsFromTree, swapAdjacentSplitLeaves, and updateSplitBranchRatio keep tree well-formed", () => {
  let tree = buildRowSplitTree(["t-1", "t-2", "t-3"])!
  tree = swapAdjacentSplitLeaves(tree, "t-2", 1)
  assert.deepEqual(listSplitSessionIds(tree), ["t-1", "t-3", "t-2"])

  if (tree.kind === "branch") {
    const clamped = updateSplitBranchRatio(tree, tree.id, 0.99)
    assert.equal(clamped.kind === "branch" ? clamped.ratio : 0, 0.85)
  }

  const collapsed = removeSessionsFromTree(tree, new Set(["t-1", "t-3"]))
  assert.deepEqual(collapsed, { kind: "leaf", sessionId: "t-2" })
})

test("computeQuadrantSplitSide & computeSplitPreviewRect: maps pointer quadrant to exact half-pane drop zone", () => {
  const pane = { left: 200, top: 100, width: 400, height: 300 }
  assert.equal(computeQuadrantSplitSide(220, 250, pane), "left")
  assert.equal(computeQuadrantSplitSide(580, 250, pane), "right")
  assert.equal(computeQuadrantSplitSide(400, 115, pane), "top")
  assert.equal(computeQuadrantSplitSide(400, 385, pane), "bottom")

  assert.deepEqual(computeSplitPreviewRect(pane, "right"), {
    left: 400,
    top: 100,
    width: 200,
    height: 300,
  })
  assert.deepEqual(computeSplitPreviewRect(pane, "bottom"), {
    left: 200,
    top: 250,
    width: 400,
    height: 150,
  })
})
