import assert from "node:assert/strict"
import test from "node:test"
import { create } from "@bufbuild/protobuf"
import {
  CreateTerminalSessionResponseSchema,
  GetTerminalScreenResponseSchema,
  ListShellsResponseSchema,
  ListTerminalSessionsResponseSchema,
  TerminalRunStatus,
  TerminalSessionInfoSchema,
  TerminalShellInfoSchema,
} from "@vantaloom/contracts"
import { joinRootAndRelDir, TerminalCommandsClient } from "./terminal-commands-client"
import { TerminalShellsStore } from "./terminal-shells-store"
import { type TerminalRpcClient, TerminalStreamBuffer } from "./terminal-stream-buffer"

test("joinRootAndRelDir: uses OS/path-aware separators instead of hardcoded backslash", () => {
  assert.equal(joinRootAndRelDir("/Users/alice/project", "packages/core"), "/Users/alice/project/packages/core")
  assert.equal(joinRootAndRelDir("/", "var/log"), "/var/log")
  assert.equal(joinRootAndRelDir("D:\\Projects\\Vantaloom", "apps/workbench"), "D:\\Projects\\Vantaloom\\apps\\workbench")
  assert.equal(joinRootAndRelDir("C:\\", "Users\\Allay"), "C:\\Users\\Allay")
})

test("TerminalStreamBuffer: prunes server-deleted sessions on applySnapshot and sets screenLoaded only after getTerminalScreen succeeds", async () => {
  let failScreen = true
  const rpc = {
    async getTerminalScreen() {
      if (failScreen) throw new Error("temporary network drop")
      return create(GetTerminalScreenResponseSchema, {
        exists: true,
        screen: new TextEncoder().encode("hello unix\r\n"),
        writeOffset: 12n,
      })
    },
  } as unknown as TerminalRpcClient

  const buffer = new TerminalStreamBuffer({
    subscriberId: "sub-1",
    isConnected: () => true,
    rpc: () => rpc,
    emit: () => {},
  })

  buffer.applySnapshot("linux-node", [
    create(TerminalSessionInfoSchema, {
      id: "s1",
      shell: "zsh",
      cwd: "/home/dev",
      os: "linux",
      status: TerminalRunStatus.RUNNING,
      generation: 1,
    }),
    create(TerminalSessionInfoSchema, {
      id: "s2",
      shell: "bash",
      cwd: "/home/dev",
      os: "linux",
      status: TerminalRunStatus.RUNNING,
      generation: 1,
    }),
  ])

  await new Promise((r) => setTimeout(r, 10))
  const rec1 = buffer.records.get("s1")!
  // Because getTerminalScreen failed first time, screenLoaded MUST remain false so retries succeed!
  assert.equal(rec1.screenLoaded, false)

  failScreen = false
  await buffer.fetchInitialScreen("s1")
  assert.equal(rec1.screenLoaded, true)
  assert.equal(rec1.screen, "hello unix\r\n")

  // Next server snapshot omits "s2" -> must prune "s2"
  buffer.applySnapshot("linux-node", [
    create(TerminalSessionInfoSchema, {
      id: "s1",
      shell: "zsh",
      cwd: "/home/dev",
      os: "linux",
      status: TerminalRunStatus.RUNNING,
      generation: 1,
    }),
  ])
  assert.equal(buffer.records.has("s1"), true)
  assert.equal(buffer.records.has("s2"), false)
})

test("TerminalCommandsClient: routes remote machine via X-Vantaloom-Node-Id, avoids C:\\ fabrication, and rolls back failed restart/close/rename", async () => {
  const toasted: string[] = []
  const seenCreateHeaders: Array<Record<string, string> | undefined> = []

  const rpc = {
    async createTerminalSession(
      req: { preferredId: string; cwd: string },
      opts?: { headers?: Record<string, string> }
    ) {
      seenCreateHeaders.push(opts?.headers)
      return create(CreateTerminalSessionResponseSchema, {
        session: create(TerminalSessionInfoSchema, {
          id: req.preferredId,
          cwd: req.cwd || "/home/remote",
          shell: "zsh",
          os: "darwin",
          status: TerminalRunStatus.RUNNING,
          generation: 1,
        }),
      })
    },
    async restartTerminalSession() {
      throw new Error("pty daemon unavailable")
    },
    async renameTerminalSession() {
      throw new Error("rename rejected")
    },
    async closeTerminalSession() {
      throw new Error("close rejected")
    },
    streamTerminalEvents() {
      return (async function* () {})()
    },
  } as unknown as TerminalRpcClient

  const buffer = new TerminalStreamBuffer({
    subscriberId: "sub-2",
    isConnected: () => true,
    rpc: () => rpc,
    emit: () => {},
  })

  const client = new TerminalCommandsClient({
    isConnected: () => true,
    rpc: () => rpc,
    scheduleRpc: (_qos, task) => task(new AbortController().signal),
    buffer,
    rootsForConversation: () => [],
    shellsForNode: () => [],
    recordAudit: () => {},
    toastError: (msg) => toasted.push(msg),
    emit: () => {},
  })

  const created = client.create("conv-1", { machine: "mac-mini" })
  // Must NOT hardcode "C:\\" when cwd is unspecified!
  assert.equal(created.cwd, "")
  await new Promise((r) => setTimeout(r, 10))
  assert.deepEqual(seenCreateHeaders[0], { "X-Vantaloom-Node-Id": "mac-mini" })

  const rec = buffer.records.get(created.id)!
  rec.session = { ...rec.session, status: "exited", exitCode: 0, generation: 1 }
  rec.screen = "prior output"

  // Failed restart reverts status back to "exited" and generation 1
  client.restart(created.id)
  assert.equal(buffer.records.get(created.id)?.session.status, "running")
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(buffer.records.get(created.id)?.session.status, "exited")
  assert.equal(buffer.records.get(created.id)?.session.generation, 1)
  assert.equal(buffer.records.get(created.id)?.screen, "prior output")

  // Failed rename reverts name
  client.rename(created.id, "Custom Title")
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(buffer.records.get(created.id)?.session.name, undefined)

  // Failed close restores session record
  client.close(created.id)
  assert.equal(buffer.records.has(created.id), false)
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(buffer.records.has(created.id), true)
  assert.equal(toasted.length, 3)

  buffer.stopAllStreams()
})

test("TerminalCommandsClient.create: re-keys buffer.records when server assigns res.session.id !== preferredId", async () => {
  const writtenSessionIds: string[] = []
  const rpc = {
    async createTerminalSession(req: { preferredId: string }) {
      await new Promise((r) => setTimeout(r, 5))
      return create(CreateTerminalSessionResponseSchema, {
        session: create(TerminalSessionInfoSchema, {
          id: `srv-${req.preferredId}`,
          cwd: "/home/dev",
          shell: "bash",
          os: "linux",
          status: TerminalRunStatus.RUNNING,
          generation: 1,
        }),
      })
    },
    async writeTerminalInput(req: { sessionId: string }) {
      writtenSessionIds.push(req.sessionId)
      return {}
    },
    async ackTerminalOutput() {
      return {}
    },
    streamTerminalEvents() {
      return (async function* () {})()
    },
  } as unknown as TerminalRpcClient

  const buffer = new TerminalStreamBuffer({
    subscriberId: "sub-3",
    isConnected: () => true,
    rpc: () => rpc,
    emit: () => {},
  })

  const client = new TerminalCommandsClient({
    isConnected: () => true,
    rpc: () => rpc,
    scheduleRpc: (_qos, task) => task(new AbortController().signal),
    buffer,
    rootsForConversation: () => [],
    shellsForNode: () => [],
    recordAudit: () => {},
    toastError: () => {},
    emit: () => {},
  })

  const optimistic = client.create("conv-2", { machine: "linux-box" })
  const preferredId = optimistic.id
  const actualId = `srv-${preferredId}`
  client.write(preferredId, "pwd\n")

  await new Promise((r) => setTimeout(r, 20))
  assert.equal(buffer.records.has(preferredId), false)
  assert.equal(buffer.records.has(actualId), true)
  assert.deepEqual(writtenSessionIds, [actualId])

  buffer.handleOutputChunk(actualId, new TextEncoder().encode("/home/dev\r\n"), 11n)
  assert.equal(buffer.records.get(actualId)?.screen, "/home/dev\r\n")
  await new Promise((r) => setTimeout(r, 25))
  buffer.stopAllStreams()
})

// L62: ownership changes show at once, the daemon's answer wins, a failure goes back and says why.
test("TerminalCommandsClient.updateConversations: optimistic, confirmed by the daemon, reverted on failure", async () => {
  const toasted: string[] = []
  const requests: Array<{ addConversationIds: string[]; removeConversationIds: string[]; clear: boolean }> = []
  let fail = false
  const rpc = {
    async updateTerminalConversations(req: {
      sessionId: string
      addConversationIds: string[]
      removeConversationIds: string[]
      clear: boolean
    }) {
      requests.push({ addConversationIds: req.addConversationIds, removeConversationIds: req.removeConversationIds, clear: req.clear })
      if (fail) throw new Error("[unimplemented] restart vantaloom-pty")
      return {
        session: create(TerminalSessionInfoSchema, {
          id: req.sessionId,
          conversationIds: ["c1", "c2"],
          shell: "bash",
          os: "linux",
          status: TerminalRunStatus.RUNNING,
          generation: 1,
        }),
      }
    },
    streamTerminalEvents() {
      return (async function* () {})()
    },
  } as unknown as TerminalRpcClient
  const buffer = new TerminalStreamBuffer({ subscriberId: "sub-4", isConnected: () => true, rpc: () => rpc, emit: () => {} })
  buffer.upsertSession("local", create(TerminalSessionInfoSchema, { id: "t1", conversationIds: ["c1"], status: TerminalRunStatus.RUNNING, generation: 1 }))
  const client = new TerminalCommandsClient({
    isConnected: () => true,
    rpc: () => rpc,
    scheduleRpc: (_qos, task) => task(new AbortController().signal),
    buffer,
    rootsForConversation: () => [],
    shellsForNode: () => [],
    recordAudit: () => {},
    toastError: (msg) => toasted.push(msg),
    emit: () => {},
  })

  const pending = client.updateConversations("t1", { add: ["c2"] })
  assert.deepEqual(buffer.records.get("t1")?.session.conversationIds, ["c1", "c2"], "shown at once")
  await pending
  assert.deepEqual(requests[0], { addConversationIds: ["c2"], removeConversationIds: [], clear: false })
  assert.deepEqual(buffer.records.get("t1")?.session.conversationIds, ["c1", "c2"])

  fail = true
  await assert.rejects(client.updateConversations("t1", { clear: true }))
  assert.deepEqual(buffer.records.get("t1")?.session.conversationIds, ["c1", "c2"], "reverted")
  assert.equal(toasted.length, 1, "the failure is said")
  buffer.stopAllStreams()
})

test("H-07: TerminalShellsStore & TerminalCommandsClient normalize canonical self node-<12hex> in shells(), shellsError(), retryShells(), and create()", async () => {
  const canonicalSelf = "node-self-998877665544"
  const listShellHeaders: Array<string | undefined> = []
  let failShells = true

  const normalizeNode = (id?: string | null): string => {
    const clean = id?.trim() || ""
    if (!clean || clean === "local" || clean === canonicalSelf) return "local"
    return clean
  }

  const rpc = {
    listShells: async (_req: unknown, opts?: { headers?: Record<string, string> }) => {
      listShellHeaders.push(opts?.headers?.["X-Vantaloom-Node-Id"])
      if (failShells) throw new Error("[unavailable] daemon warming up")
      return create(ListShellsResponseSchema, {
        shells: [create(TerminalShellInfoSchema, { id: "pwsh", label: "PowerShell", program: "pwsh" })],
      })
    },
    listTerminalSessions: async () => create(ListTerminalSessionsResponseSchema, { sessions: [] }),
    createTerminalSession: async (req: { preferredId: string }) =>
      create(CreateTerminalSessionResponseSchema, {
        session: create(TerminalSessionInfoSchema, {
          id: req.preferredId,
          machine: canonicalSelf,
          shell: "pwsh",
          os: "windows",
          status: TerminalRunStatus.RUNNING,
          generation: 1,
        }),
      }),
    streamTerminalEvents: () => (async function* () {})(),
  } as unknown as TerminalRpcClient

  const buffer = new TerminalStreamBuffer({
    subscriberId: "sub-norm",
    isConnected: () => true,
    normalizeNode,
    rpc: () => rpc,
    emit: () => {},
  })

  const shellsStore = new TerminalShellsStore({
    isConnected: () => true,
    normalizeNode,
    rpc: () => rpc,
    buffer,
    emit: () => {},
  })

  const commands = new TerminalCommandsClient({
    isConnected: () => true,
    rpc: () => rpc,
    scheduleRpc: (_qos, fn) => fn(new AbortController().signal),
    buffer,
    normalizeNode,
    rootsForConversation: () => [],
    shellsForNode: (nodeId) => shellsStore.shells({ id: nodeId }),
    ensureNodeBootstrapped: (nodeId) => shellsStore.ensureNodeBootstrapped(nodeId),
    recordAudit: () => {},
    toastError: () => {},
    emit: () => {},
  })

  try {
    shellsStore.ensureNodeBootstrapped("local", true)
    await new Promise((r) => setTimeout(r, 15))

    // Error recorded on "local" bootstrap is immediately visible when queried with { id: canonicalSelf }!
    assert.equal(shellsStore.shellsError({ id: canonicalSelf }), "daemon warming up")
    assert.equal(shellsStore.shellsError({ id: "local" }), "daemon warming up")

    // Retrying with { id: canonicalSelf } clears and reloads "local" without sending X-Vantaloom-Node-Id!
    failShells = false
    shellsStore.retryShells({ id: canonicalSelf })
    await new Promise((r) => setTimeout(r, 15))

    assert.equal(shellsStore.shellsError({ id: canonicalSelf }), "")
    assert.equal(shellsStore.shells({ id: canonicalSelf }).length, 1)
    assert.equal(shellsStore.shells({ id: "local" })[0]?.id, "pwsh")
    assert.ok(listShellHeaders.every((h) => h === undefined))

    const created = commands.create("conv-local", { machine: canonicalSelf })
    assert.equal(created.machine, undefined, "canonical self machine normalizes to local undefined")
    await new Promise((r) => setTimeout(r, 15))
    assert.equal(buffer.records.get(created.id)?.session.machine, undefined)
  } finally {
    buffer.stopAllStreams()
  }
})

test("TerminalStreamBuffer: a machine that is gone takes only its own terminals along", () => {
  let emitted = 0
  const buffer = new TerminalStreamBuffer({
    subscriberId: "sub-gone",
    isConnected: () => false,
    rpc: () => ({}) as TerminalRpcClient,
    emit: () => emitted++,
  })
  const terminal = (id: string) => create(TerminalSessionInfoSchema, { id, shell: "bash", status: TerminalRunStatus.RUNNING, generation: 1 })
  buffer.applySnapshot("local", [terminal("mine")])
  buffer.applySnapshot("nas", [terminal("theirs")])
  assert.deepEqual(new Set(buffer.nodeIds()), new Set(["local", "nas"]))

  emitted = 0
  buffer.forgetNode("nas")
  assert.deepEqual([...buffer.records.keys()], ["mine"])
  buffer.forgetNode("nas")
  assert.equal(emitted, 1)
})
