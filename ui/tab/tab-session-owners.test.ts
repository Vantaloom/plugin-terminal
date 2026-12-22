import assert from "node:assert/strict"
import test from "node:test"
import type { TabInstance } from "@vantaloom/workbench-kernel"

import type { TerminalConversationChange, TerminalSession } from "../sessions/api"

import {
  bindTabOwner,
  detachTabSessions,
  ownerOf,
  releaseTabSessions,
  resetTerminalTabOwners,
  terminalLeaveAction,
} from "./tab-session-owners"

function makeSession(id: string, conversationIds: readonly string[] = ["conv-1"]): TerminalSession {
  return {
    id,
    conversationIds,
    autoName: "zsh",
    cwd: "/workspace",
    shell: "zsh",
    status: "running",
    os: "linux",
    generation: 1,
  }
}

function fakeSessions(alive: Map<string, TerminalSession>) {
  const closed: string[] = []
  const left: Array<{ id: string; change: TerminalConversationChange }> = []
  return {
    closed,
    left,
    service: {
      get: (id: string) => alive.get(id),
      close: (id: string) => {
        closed.push(id)
        alive.delete(id)
      },
      updateConversations: async (id: string, change: TerminalConversationChange) => {
        left.push({ id, change })
      },
    },
  }
}

test("detachTabSessions: closes detached PTY sessions unless still owned/rendered by another open tab", () => {
  resetTerminalTabOwners()
  const alive = new Map<string, TerminalSession>([
    ["pty-1", makeSession("pty-1")],
    ["pty-2", makeSession("pty-2")],
    ["pty-shared", makeSession("pty-shared")],
  ])
  const tabA: TabInstance = { id: "tab-a", kind: "terminal", title: "Term A", params: { sessionId: "pty-1" } }
  const tabB: TabInstance = { id: "tab-b", kind: "terminal", title: "Term B", params: { sessionId: "pty-shared" } }
  bindTabOwner("conv-1", "pty-1", "tab-a")
  bindTabOwner("conv-1", "pty-2", "tab-a")
  bindTabOwner("conv-1", "pty-shared", "tab-b")
  const { service, closed } = fakeSessions(alive)

  // pty-2 has no other tab -> closed; pty-shared is still rendered in tab-b -> stays, tab-b owns it.
  const ended = detachTabSessions("tab-a", "conv-1", ["pty-2", "pty-shared"], { getGroup: () => ({ tabs: [tabA, tabB] }) }, service)
  assert.deepEqual(ended, ["pty-2"])
  assert.deepEqual(closed, ["pty-2"])
  assert.equal(alive.has("pty-shared"), true)
  assert.equal(ownerOf("conv-1", "pty-shared"), "tab-b")
  resetTerminalTabOwners()
})

// L62: a terminal in several conversations leaves only the one whose tab let go of it; the others keep using it.
test("detachTabSessions: a terminal other conversations use leaves this conversation instead of closing", () => {
  resetTerminalTabOwners()
  const alive = new Map<string, TerminalSession>([
    ["pty-shared", makeSession("pty-shared", ["conv-1", "conv-2"])],
    ["pty-theirs", makeSession("pty-theirs", ["conv-2"])],
  ])
  const { service, closed, left } = fakeSessions(alive)
  const ended = detachTabSessions("tab-a", "conv-1", ["pty-shared", "pty-theirs"], { getGroup: () => ({ tabs: [] }) }, service)
  assert.deepEqual(ended, [])
  assert.deepEqual(closed, [])
  assert.deepEqual(left, [{ id: "pty-shared", change: { remove: ["conv-1"] } }])
  resetTerminalTabOwners()
})

test("terminalLeaveAction", () => {
  assert.equal(terminalLeaveAction(undefined, "c1"), "gone")
  assert.equal(terminalLeaveAction({ conversationIds: ["c1"] }, "c1"), "close")
  assert.equal(terminalLeaveAction({ conversationIds: [] }, "c1"), "close")
  assert.equal(terminalLeaveAction({ conversationIds: ["c1", "c2"] }, "c1"), "leave")
  assert.equal(terminalLeaveAction({ conversationIds: ["c2"] }, "c1"), "keep")
})

// The same terminal shown in two conversations' tabs: each conversation's tab owns it there (no copy is made).
test("owners are per conversation", () => {
  resetTerminalTabOwners()
  bindTabOwner("conv-1", "pty-1", "tab-a")
  bindTabOwner("conv-2", "pty-1", "tab-b")
  assert.equal(ownerOf("conv-1", "pty-1"), "tab-a")
  assert.equal(ownerOf("conv-2", "pty-1"), "tab-b")
  assert.deepEqual(releaseTabSessions({ id: "tab-a", kind: "terminal", params: { sessionId: "pty-1" } }, "conv-1"), ["pty-1"])
  assert.equal(ownerOf("conv-2", "pty-1"), "tab-b")
  resetTerminalTabOwners()
})
