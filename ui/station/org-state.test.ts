import assert from "node:assert/strict"
import test from "node:test"

import { createUiStateHandleForTests } from "@vantaloom/plugin-sdk/plugins/settings/contract"

import {
  attachTerminalOrgState,
  currentOrg,
  deleteTerminalFolder,
  setTerminalItemPlacement,
  upsertTerminalFolder,
} from "./org-state"
import { decodeTerminalOrg, TERMINAL_STATION_UI_STATE, TERMINALS_ORG_KEY, TERMINALS_VIEW_KEY } from "./ui-state"

test("terminal folders and placements read and write through the UI-state handle", async () => {
  const handle = createUiStateHandleForTests("builtin.terminal-station", {
    [TERMINALS_ORG_KEY]: { folders: [{ id: "f1", name: "Builds", sortOrder: 1000 }], placements: {} },
  })
  const detach = attachTerminalOrgState(handle)
  try {
    assert.equal(currentOrg().folders[0]?.name, "Builds")

    const sub = upsertTerminalFolder("Logs", "f2", { parentFolderId: "f1" })
    assert.deepEqual(sub, { id: "f2", name: "Logs", parentFolderId: "f1", sortOrder: 2000 })
    setTerminalItemPlacement("term-1", { folderId: "f2", sortOrder: 5 })
    await Promise.resolve()
    assert.equal(handle.writes.length, 2, "each change is one write to the backend namespace")
    assert.deepEqual(currentOrg().placements["term-1"], { folderId: "f2", sortOrder: 5 })

    // Another window changed the org: the next read sees it.
    handle.set(TERMINALS_ORG_KEY, { folders: [{ id: "f9", name: "Remote" }], placements: {} })
    assert.deepEqual(currentOrg().folders.map((f) => f.id), ["f9"])

    handle.set(TERMINALS_ORG_KEY, {
      folders: [
        { id: "a", name: "A" },
        { id: "b", name: "B", parentFolderId: "a" },
      ],
      placements: { t: { folderId: "a" } },
    })
    deleteTerminalFolder("a")
    await Promise.resolve()
    const after = currentOrg()
    assert.deepEqual(after.folders, [{ id: "b", name: "B", parentFolderId: undefined }])
    assert.equal(after.placements.t?.folderId, undefined)
  } finally {
    detach()
  }
  assert.throws(() => currentOrg(), /not attached/)
})

test("terminal-station migrates its old localStorage view and org once", async () => {
  const stored: Record<string, string> = {
    "vtl.v3.terminals.view": JSON.stringify({ sort: "name" }),
    "vtl.v3.terminals.org": JSON.stringify({ folders: [{ id: "x", name: "X" }, { bad: true }], placements: { t: { folderId: "x" } } }),
  }
  const entries = await TERMINAL_STATION_UI_STATE.legacy!.read((key) => stored[key] ?? null)
  assert.deepEqual(entries[TERMINALS_VIEW_KEY], { sort: "name" })
  assert.deepEqual(entries[TERMINALS_ORG_KEY], decodeTerminalOrg(JSON.parse(stored["vtl.v3.terminals.org"]!)))
  assert.deepEqual(TERMINAL_STATION_UI_STATE.legacy!.keys, ["vtl.v3.terminals.view", "vtl.v3.terminals.org"])
  assert.deepEqual(await TERMINAL_STATION_UI_STATE.legacy!.read(() => null), {})
})
