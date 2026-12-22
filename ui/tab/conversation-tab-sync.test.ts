// 会话侧边栏的终端标签跟着终端的所属会话走（L62）。

import assert from "node:assert/strict"
import test from "node:test"
import type { TabInstance } from "@vantaloom/workbench-kernel"

import {
  applyTerminalTabSync,
  planTerminalTabSync,
  type TerminalMembership,
  type TerminalTabsPort,
} from "./conversation-tab-sync"
import { consumeTabDetaching, resetTerminalTabOwners } from "./tab-session-owners"

test("planTerminalTabSync: joined conversations show the terminal, left ones hide it, closed terminals are not hidden here", () => {
  const prev: TerminalMembership = new Map([
    ["t1", ["c1"]],
    ["t2", ["c1", "c2"]],
    ["t3", ["c3"]],
  ])
  const next: TerminalMembership = new Map([
    ["t1", ["c1", "c4"]], // added to c4 (dialog / drag into its tabs)
    ["t2", []], // dragged out of the folder: a user terminal now
    ["t4", ["c1"]], // opened by an agent in c1
  ])
  const plan = planTerminalTabSync(prev, next)
  assert.deepEqual(plan.show, [
    { groupId: "c4", sessionId: "t1" },
    { groupId: "c1", sessionId: "t4" },
  ])
  assert.deepEqual(plan.hide, [
    { groupId: "c1", sessionId: "t2" },
    { groupId: "c2", sessionId: "t2" },
  ])
  // First sync after a reload: every membership shows.
  assert.equal(planTerminalTabSync(new Map(), prev).show.length, 4)
})

function fakeTabs(groups: Record<string, TabInstance[]>) {
  const opened: Array<{ groupId: string; params?: Record<string, unknown>; activate?: boolean }> = []
  const closed: Array<{ groupId: string; tabId: string }> = []
  const port: TerminalTabsPort = {
    getGroup: (groupId) => ({ tabs: groups[groupId] ?? [] }),
    open: (groupId, _kind, options) => {
      opened.push({ groupId, params: options.params, activate: options.activate })
      const tab: TabInstance = { id: `tab-${opened.length}`, kind: "terminal", params: options.params, key: options.key }
      ;(groups[groupId] ??= []).push(tab)
      return tab.id
    },
    close: (groupId, tabId) => {
      closed.push({ groupId, tabId })
      groups[groupId] = (groups[groupId] ?? []).filter((t) => t.id !== tabId)
    },
    update: (groupId, tabId, patch) => {
      groups[groupId] = (groups[groupId] ?? []).map((t) => (t.id === tabId ? { ...t, ...patch } : t))
    },
  }
  return { port, opened, closed, groups }
}

test("applyTerminalTabSync: opens without stealing focus, skips a tab already showing it, detaches without closing the terminal", () => {
  resetTerminalTabOwners()
  const split = {
    kind: "branch",
    id: "b1",
    direction: "row",
    ratio: 0.5,
    first: { kind: "leaf", sessionId: "t2" },
    second: { kind: "leaf", sessionId: "t5" },
  }
  const { port, opened, closed, groups } = fakeTabs({
    c1: [
      { id: "tab-own", kind: "terminal", params: { sessionId: "t1" } },
      { id: "tab-single", kind: "terminal", params: { sessionId: "t2" } },
    ],
    c2: [{ id: "tab-split", kind: "terminal", params: { sessionId: "t2", splitTree: split } }],
  })
  applyTerminalTabSync(
    {
      show: [
        { groupId: "c1", sessionId: "t1" }, // already has a tab
        { groupId: "c3", sessionId: "t1" },
      ],
      hide: [
        { groupId: "c1", sessionId: "t2" },
        { groupId: "c2", sessionId: "t2" },
      ],
    },
    port,
    () => "dev"
  )
  assert.deepEqual(opened, [{ groupId: "c3", params: { sessionId: "t1" }, activate: false }])
  // The single tab is closed as a detach (its terminal is not ended); the split tab just loses that pane.
  assert.deepEqual(closed, [{ groupId: "c1", tabId: "tab-single" }])
  assert.equal(consumeTabDetaching("tab-single"), true)
  const splitTab = groups.c2![0]!
  assert.equal(splitTab.params?.sessionId, "t5")
  assert.equal(splitTab.params?.splitTree, undefined)
  resetTerminalTabOwners()
})
