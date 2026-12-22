// 左轨「终端」里的归属（L62）：分组、拖进拖出、删会话时的两种选择、选会话的列表。

import assert from "node:assert/strict"
import test from "node:test"

import type { TerminalConversationChange, TerminalSession } from "../sessions/api"
import { applyConversationChange } from "../sessions/contract"

import { conversationTerminalsDeleteGuard } from "./delete-guard"
import { ownershipMoveForDrop, pickableConversations, planDeleteChoice } from "./terminal-ownership"
import { AGENT_TERMINALS_FOLDER_ID, assembleTopLevelUnits, passesTerminalFilters } from "./tree-filters"

function term(id: string, conversationIds: readonly string[] = []): TerminalSession {
  return { id, conversationIds, autoName: id, cwd: "/w", shell: "bash", status: "running", os: "linux", generation: 1 }
}

test("agent terminals go in the fixed folder, user terminals stay where the user put them", () => {
  const mine = term("u1")
  const placed = term("u2")
  const agent = term("a1", ["c1"])
  const shared = term("a2", ["c1", "c2"])
  const units = assembleTopLevelUnits({
    filteredTerminals: [mine, placed, agent, shared],
    splits: [
      { id: "s-agents", root: { kind: "leaf", sessionId: "x" }, members: ["a3", "a4"] },
      { id: "s-mixed", root: { kind: "leaf", sessionId: "x" }, members: ["u3", "a5"] },
    ],
    placements: { u2: { folderId: "f1" }, a1: { folderId: "f1" } },
    validFolderIds: new Set(["f1"]),
    sort: "recent",
  })
  const folderOf = Object.fromEntries(units.map((u) => [u.key, u.folderId]))
  assert.deepEqual(folderOf, { a2: AGENT_TERMINALS_FOLDER_ID, a1: AGENT_TERMINALS_FOLDER_ID, u2: "f1", u1: "" })

  const withSplits = assembleTopLevelUnits({
    filteredTerminals: [term("a3", ["c1"]), term("a4", ["c2"]), term("u3"), term("a5", ["c1"])],
    splits: [
      { id: "s-agents", root: { kind: "leaf", sessionId: "x" }, members: ["a3", "a4"] },
      { id: "s-mixed", root: { kind: "leaf", sessionId: "x" }, members: ["u3", "a5"] },
    ],
    placements: {},
    validFolderIds: new Set(),
    sort: "recent",
  })
  const splitFolder = Object.fromEntries(withSplits.map((u) => [u.key, u.folderId]))
  assert.deepEqual(splitFolder, { "split:s-mixed": "", "split:s-agents": AGENT_TERMINALS_FOLDER_ID })

  // "Show conversation terminals" off hides the agent terminals (the whole folder).
  assert.equal(passesTerminalFilters(agent, {}, false), false)
  assert.equal(passesTerminalFilters(mine, {}, false), true)
})

test("dragging into and out of the agent folder", () => {
  const user = term("u1")
  const agent = term("a1", ["c1"])
  assert.deepEqual(ownershipMoveForDrop([agent], ""), { kind: "to-user", sessionIds: ["a1"] })
  assert.deepEqual(ownershipMoveForDrop([agent], "f1"), { kind: "to-user", sessionIds: ["a1"] })
  assert.deepEqual(ownershipMoveForDrop([user], AGENT_TERMINALS_FOLDER_ID), { kind: "assign", sessionIds: ["u1"] })
  assert.deepEqual(ownershipMoveForDrop([agent], AGENT_TERMINALS_FOLDER_ID), { kind: "none" })
  assert.deepEqual(ownershipMoveForDrop([user], "f1"), { kind: "none" })
  // A split group dragged in: only its user terminals need a conversation.
  assert.deepEqual(ownershipMoveForDrop([user, agent], AGENT_TERMINALS_FOLDER_ID), { kind: "assign", sessionIds: ["u1"] })
  // Joining a split changes no ownership.
  assert.deepEqual(ownershipMoveForDrop([agent], "split:s1"), { kind: "none" })
})

test("the ownership change rule matches the daemon's", () => {
  assert.deepEqual(applyConversationChange(["c1"], { add: ["c2", "c1"] }), ["c1", "c2"])
  assert.deepEqual(applyConversationChange(["c1", "c2"], { remove: ["c1"] }), ["c2"])
  assert.deepEqual(applyConversationChange(["c1", "c2"], { clear: true }), [])
  assert.deepEqual(applyConversationChange(["c1"], { clear: true, add: ["c3"] }), ["c3"])
})

test("deleting a conversation with terminals: cancel, close, move out", async () => {
  const solo = term("t1", ["c1"])
  const shared = term("t2", ["c1", "c2"])
  const calls: Array<{ id: string; change: TerminalConversationChange }> = []
  const ok = async (id: string, change: TerminalConversationChange) => {
    calls.push({ id, change })
  }

  assert.equal(await planDeleteChoice("cancel", "c1", [solo], ok), null)
  // Close: the host ends what is only this conversation's; a shared terminal lives on, so what it holds is kept.
  assert.deepEqual(await planDeleteChoice("close", "c1", [solo], ok), { keepFilesInUse: false })
  assert.deepEqual(await planDeleteChoice("close", "c1", [solo, shared], ok), { keepFilesInUse: true })
  assert.deepEqual(calls, [])
  // Move out: the conversation leaves every terminal first, then the delete keeps what they hold.
  assert.deepEqual(await planDeleteChoice("move-out", "c1", [solo, shared], ok), { keepFilesInUse: true })
  assert.deepEqual(calls, [
    { id: "t1", change: { remove: ["c1"] } },
    { id: "t2", change: { remove: ["c1"] } },
  ])
  // One of them cannot be moved out: no delete (the service already said why).
  const failing = async (id: string) => {
    if (id === "t2") throw new Error("old daemon")
  }
  assert.equal(await planDeleteChoice("move-out", "c1", [solo, shared], failing), null)
})

test("the delete guard only asks when the conversation has terminals", async () => {
  const asked: Array<{ conversationId: string; ids: readonly string[] }> = []
  const removed: string[] = []
  const guard = conversationTerminalsDeleteGuard(
    () => ({
      list: () => [term("t1", ["c1"]), term("t2", ["c2"]), term("t3")],
      updateConversations: async (id: string) => {
        removed.push(id)
      },
    }),
    async (conversationId, ids) => {
      asked.push({ conversationId, ids })
      return "move-out"
    }
  )
  assert.deepEqual(guard.beforeDelete("c-empty"), {}, "no terminal: answers right away, no prompt")
  assert.deepEqual(asked, [])
  assert.deepEqual(await guard.beforeDelete("c1"), { keepFilesInUse: true })
  assert.deepEqual(asked, [{ conversationId: "c1", ids: ["t1"] }])
  assert.deepEqual(removed, ["t1"])
})

test("the conversation picker lists every conversation alike and filters by name", () => {
  const records = [
    { id: "c1", title: "修 bug" },
    { id: "c2", title: "Release notes", projectTitle: "Vantaloom" },
    { id: "c3", title: "另一个" },
  ]
  assert.deepEqual(pickableConversations(records, "", new Set(["c3"])).map((r) => r.id), ["c1", "c2"])
  assert.deepEqual(pickableConversations(records, "vanta", new Set()).map((r) => r.id), ["c2"])
  assert.deepEqual(pickableConversations(records, "BUG", new Set()).map((r) => r.id), ["c1"])
})
