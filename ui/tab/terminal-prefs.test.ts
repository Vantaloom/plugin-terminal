import assert from "node:assert/strict"
import test from "node:test"

import { sanitizeTerminalPrefs, TERMINAL_PREFS_KEY, TERMINAL_UI_STATE } from "./terminal-prefs"

test("terminal prefs migrate from localStorage once and are clamped to their ranges", async () => {
  const legacy = JSON.stringify({ fontSize: 40, background: "navy", scrollback: 7 })
  const entries = await TERMINAL_UI_STATE.legacy!.read((k) => (k === "vtl.v3.terminal.prefs" ? legacy : null))
  const prefs = entries[TERMINAL_PREFS_KEY] as ReturnType<typeof sanitizeTerminalPrefs>
  assert.equal(prefs.fontSize, 28)
  assert.equal(prefs.background, "navy")
  assert.equal(prefs.scrollback, 5_000)
  assert.deepEqual(await TERMINAL_UI_STATE.legacy!.read(() => null), {})
  assert.equal(TERMINAL_UI_STATE.namespace, "builtin.tab-terminal")
  // What the hook stores after a patch is already sanitized.
  assert.equal(sanitizeTerminalPrefs({ ...sanitizeTerminalPrefs(undefined), fontSize: 3 }).fontSize, 8)
})
