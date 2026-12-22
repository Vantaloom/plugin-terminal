import { create } from "@bufbuild/protobuf"
import {
  CloseTerminalSessionRequestSchema,
  CreateTerminalSessionRequestSchema,
  DropTerminalFileRequestSchema,
  QosTier,
  RenameTerminalSessionRequestSchema,
  ResizeTerminalRequestSchema,
  RestartTerminalSessionRequestSchema,
  UpdateTerminalConversationsRequestSchema,
  WriteTerminalInputRequestSchema,
} from "@vantaloom/contracts"

import type { WorkspaceRoot } from "@vantaloom/plugin-sdk/plugins/workspace-files/api"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import type { TerminalCreateOptions, TerminalSession, TerminalShell } from "../api"
import { applyConversationChange, type TerminalConversationChange } from "../contract"
import { NS } from "../i18n"
import {
  CORPSE_TAIL,
  inferHostOs,
  type LiveSessionRecord,
  makeCmdMeta,
  mapProtoSession,
  nodeHeaders,
  type TerminalRpcClient,
  type TerminalStreamBuffer,
} from "./terminal-stream-buffer"

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/**
 * Joins a workspace root `displayPath` and relative `dir` using the target root's actual
 * path convention (`\` for Windows drive/UNC paths, `/` for Unix paths) instead of hardcoded `\`.
 */
export function joinRootAndRelDir(displayPath: string, relDir: string): string {
  const parts = relDir.split(/[\\/]/).filter(Boolean)
  if (parts.length === 0) return displayPath
  const isWin = /^[A-Za-z]:/.test(displayPath) || displayPath.includes("\\")
  const sep = isWin ? "\\" : "/"
  const trimmedBase =
    !isWin && displayPath === "/"
      ? ""
      : isWin && /^[A-Za-z]:\\$/.test(displayPath)
        ? displayPath.slice(0, 2)
        : displayPath.replace(/[\\/]+$/, "")
  return `${trimmedBase}${sep}${parts.join(sep)}`
}

export interface TerminalCommandsDeps {
  isConnected: () => boolean
  rpc: () => TerminalRpcClient
  scheduleRpc: <T>(qos: QosTier, task: (signal: AbortSignal) => Promise<T>) => Promise<T>
  buffer: TerminalStreamBuffer
  normalizeNode?: (nodeId?: string) => string
  rootsForConversation: (conversationId: string | null) => readonly WorkspaceRoot[]
  conversationNodeId?: (conversationId: string) => string
  machineNameForNode?: (nodeId: string) => string | undefined
  shellsForNode: (nodeId: string) => readonly TerminalShell[]
  ensureNodeBootstrapped?: (nodeId: string) => void
  recordAudit: (action: string) => void
  toastError: (message: string) => void
  emit: () => void
}

export class TerminalCommandsClient {
  private readonly deps: TerminalCommandsDeps
  private counter = 0

  constructor(deps: TerminalCommandsDeps) {
    this.deps = deps
  }

  private normalizeNode(nodeId?: string): string {
    return this.deps.normalizeNode ? this.deps.normalizeNode(nodeId) : (nodeId?.trim() || "local")
  }

  create(conversationId: string, options: TerminalCreateOptions = {}): TerminalSession {
    const roots = this.deps.rootsForConversation(conversationId || null)
    const root = options.root ? roots.find((r) => r.id === options.root) : roots[0]
    const convMachine = conversationId ? this.deps.conversationNodeId?.(conversationId) : undefined
    const optNode = this.normalizeNode(options.machine)
    const rootNode = this.normalizeNode(root?.machine)
    const convNode = this.normalizeNode(convMachine)
    const nodeId =
      optNode !== "local"
        ? optNode
        : rootNode !== "local"
          ? rootNode
          : convNode !== "local"
            ? convNode
            : "local"
    const resolvedMachineName =
      options.machineName ??
      root?.machineName ??
      (nodeId !== "local" ? this.deps.machineNameForNode?.(nodeId) : undefined)

    let cwd = options.cwd ?? root?.displayPath ?? ""
    if (!options.cwd && root && options.dir) {
      cwd = joinRootAndRelDir(root.displayPath, options.dir)
    }

    const nodeShells = this.deps.shellsForNode(nodeId)
    this.deps.ensureNodeBootstrapped?.(nodeId)
    const chosenShell = options.shell
      ? nodeShells.find((s) => s.id === options.shell || s.program === options.shell)
      : nodeShells[0]
    const shellId = options.shell ?? ""
    const shellProgram = chosenShell?.program ?? options.shell ?? ""
    const nodeTag =
      nodeId !== "local"
        ? nodeId
            .toLowerCase()
            .replace(/^node-/, "")
            .replace(/[^a-z0-9]/g, "")
            .slice(0, 6)
        : ""
    const id = nodeTag
      ? `term-${nodeTag}-${Date.now().toString(36)}-${++this.counter}`
      : `term-${Date.now().toString(36)}-${++this.counter}`
    const conversationIds: readonly string[] = conversationId ? [conversationId] : []

    if (!this.deps.isConnected()) {
      this.deps.toastError(t(NS, "error.disconnected"))
      return {
        id,
        conversationIds,
        name: options.name,
        autoName: shellProgram || t(NS, "shell.default"),
        cwd,
        shell: shellProgram,
        machine: nodeId !== "local" ? nodeId : undefined,
        machineName: resolvedMachineName,
        command: options.command,
        firstCommand: options.command?.trim() || undefined,
        status: "failed",
        exitCode: 1,
        os: inferHostOs(cwd),
        generation: 1,
      }
    }

    const optimistic: TerminalSession = {
      id,
      conversationIds,
      name: options.name,
      autoName: shellProgram || t(NS, "shell.default"),
      cwd,
      shell: shellProgram,
      machine: nodeId !== "local" ? nodeId : undefined,
      machineName: resolvedMachineName,
      command: options.command,
      firstCommand: options.command?.trim() || undefined,
      status: "running",
      os: inferHostOs(cwd),
      generation: 1,
    }

    const rec: LiveSessionRecord = {
      session: optimistic,
      nodeId,
      screen: "",
      screenLoaded: false,
      screenInflight: null,
      decoder: new TextDecoder("utf-8", { fatal: false }),
      encoder: new TextEncoder(),
      listeners: new Set(),
      cols: 80,
      rows: 24,
      createdRemote: false,
      pendingActions: [],
      latestOffset: 0n,
      ackScheduled: false,
    }
    this.deps.buffer.records.set(id, rec)
    this.deps.buffer.ensureNodeStream(nodeId)
    this.deps.emit()

    void this.deps
      .rpc()
      .createTerminalSession(
        create(CreateTerminalSessionRequestSchema, {
          meta: makeCmdMeta(QosTier.P1_CONTROL, nodeId),
          preferredId: id,
          conversationId,
          cwd,
          command: options.command ?? "",
          name: options.name ?? "",
          shellId,
          machine: nodeId !== "local" ? nodeId : "",
          machineName: options.machineName ?? "",
          cols: rec.cols,
          rows: rec.rows,
        }),
        { headers: nodeHeaders(nodeId) }
      )
      .then((res) => {
        const actualId = res.session?.id || id
        if (actualId !== id) {
          const existingActual = this.deps.buffer.records.get(actualId)
          if (this.deps.buffer.records.get(id) === rec) {
            this.deps.buffer.records.delete(id)
          }
          if (existingActual && existingActual !== rec) {
            if (existingActual.screen && !rec.screen) {
              rec.screen = existingActual.screen
              rec.screenLoaded = existingActual.screenLoaded
            }
            if (existingActual.latestOffset > rec.latestOffset) {
              rec.latestOffset = existingActual.latestOffset
            }
            for (const fn of existingActual.listeners) {
              rec.listeners.add(fn)
            }
          }
          this.deps.buffer.records.set(actualId, rec)
        }
        if (res.session) {
          rec.session = mapProtoSession(res.session, nodeId, (n) => this.normalizeNode(n))
        }
        if (res.writeOffset > rec.latestOffset) {
          rec.latestOffset = res.writeOffset
        }
        if (res.initialScreen.byteLength > 0 && !rec.screen) {
          const initialText = new TextDecoder("utf-8", { fatal: false }).decode(res.initialScreen)
          rec.screen = initialText
          rec.screenLoaded = true
          for (const fn of [...rec.listeners]) fn(initialText)
        }
        rec.createdRemote = true
        const queued = rec.pendingActions.splice(0)
        for (const act of queued) act()
        this.deps.emit()
      })
      .catch((err) => {
        rec.pendingActions.length = 0
        rec.session = { ...rec.session, status: "failed", exitCode: 1 }
        this.deps.emit()
        this.deps.toastError(t(NS, "error.create", { message: errorMessage(err) }))
      })

    return optimistic
  }

  write(id: string, data: string): void {
    if (!this.deps.isConnected()) return
    const rec = this.deps.buffer.records.get(id)
    if (!rec || !data) return
    const bytes = rec.encoder.encode(data)
    const sendWrite = () => {
      void this.deps
        .scheduleRpc(QosTier.P0_INTERACTIVE, (signal) =>
          this.deps.rpc().writeTerminalInput(
            create(WriteTerminalInputRequestSchema, {
              meta: makeCmdMeta(QosTier.P0_INTERACTIVE, rec.nodeId),
              sessionId: rec.session.id,
              data: bytes,
            }),
            { signal, headers: nodeHeaders(rec.nodeId) }
          )
        )
        .catch(() => {})
    }
    if (!rec.createdRemote) {
      rec.pendingActions.push(sendWrite)
      return
    }
    sendWrite()
  }

  resize(id: string, cols: number, rows: number): void {
    if (!this.deps.isConnected()) return
    const rec = this.deps.buffer.records.get(id)
    if (!rec) return
    rec.cols = cols
    rec.rows = rows
    const sendResize = () => {
      void this.deps
        .rpc()
        .resizeTerminal(
          create(ResizeTerminalRequestSchema, {
            meta: makeCmdMeta(QosTier.P1_CONTROL, rec.nodeId),
            sessionId: rec.session.id,
            cols,
            rows,
          }),
          { headers: nodeHeaders(rec.nodeId) }
        )
        .catch(() => {})
    }
    if (!rec.createdRemote) {
      rec.pendingActions.push(sendResize)
      return
    }
    sendResize()
  }

  restart(id: string): void {
    if (!this.deps.isConnected()) {
      this.deps.toastError(t(NS, "error.disconnected"))
      return
    }
    const rec = this.deps.buffer.records.get(id)
    if (!rec) return

    const prevSession = rec.session
    const prevScreen = rec.screen
    const withTail = rec.screen + CORPSE_TAIL
    rec.screen = /\n$/.test(rec.screen) || !rec.screen ? withTail : `${withTail}\r\n`
    rec.session = {
      ...rec.session,
      status: "running",
      exitCode: undefined,
      generation: rec.session.generation + 1,
    }
    this.deps.emit()
    this.deps.recordAudit(`重新拉起终端（第 ${rec.session.generation} 代）`)

    void this.deps
      .rpc()
      .restartTerminalSession(
        create(RestartTerminalSessionRequestSchema, {
          meta: makeCmdMeta(QosTier.P1_CONTROL, rec.nodeId),
          sessionId: id,
          cols: rec.cols,
          rows: rec.rows,
        }),
        { headers: nodeHeaders(rec.nodeId) }
      )
      .then((res) => {
        if (res.session) {
          rec.session = mapProtoSession(res.session, rec.nodeId, (n) => this.normalizeNode(n))
        }
        if (res.writeOffset > rec.latestOffset) {
          rec.latestOffset = res.writeOffset
        }
        if (res.screen.byteLength > 0) {
          const nextChunk = new TextDecoder("utf-8", { fatal: false }).decode(res.screen)
          rec.screen += nextChunk
          rec.screenLoaded = true
          for (const fn of [...rec.listeners]) fn(nextChunk)
        }
        this.deps.emit()
      })
      .catch((err) => {
        rec.session = prevSession
        rec.screen = prevScreen
        this.deps.emit()
        this.deps.toastError(t(NS, "error.restart", { message: errorMessage(err) }))
      })
  }

  close(id: string): void {
    if (!this.deps.isConnected()) {
      this.deps.toastError(t(NS, "error.disconnected"))
      return
    }
    const removedRec = this.deps.buffer.records.get(id)
    if (!removedRec) return
    this.deps.buffer.records.delete(id)
    if (!this.deps.buffer.keepsStream(removedRec.nodeId)) {
      this.deps.buffer.stopNodeStream(removedRec.nodeId)
    }
    this.deps.emit()

    void this.deps
      .rpc()
      .closeTerminalSession(
        create(CloseTerminalSessionRequestSchema, {
          meta: makeCmdMeta(QosTier.P1_CONTROL, removedRec.nodeId),
          sessionId: id,
        }),
        { headers: nodeHeaders(removedRec.nodeId) }
      )
      .catch((err) => {
        if (!this.deps.buffer.records.has(id)) {
          this.deps.buffer.records.set(id, removedRec)
          this.deps.buffer.ensureNodeStream(removedRec.nodeId)
          this.deps.emit()
        }
        this.deps.toastError(t(NS, "error.close", { message: errorMessage(err) }))
      })
  }

  rename(id: string, name: string): void {
    if (!this.deps.isConnected()) {
      this.deps.toastError(t(NS, "error.disconnected"))
      return
    }
    const rec = this.deps.buffer.records.get(id)
    if (!rec) return
    const prevName = rec.session.name
    const trimmed = name.trim()
    rec.session = { ...rec.session, name: trimmed || undefined }
    this.deps.emit()

    void this.deps
      .rpc()
      .renameTerminalSession(
        create(RenameTerminalSessionRequestSchema, {
          meta: makeCmdMeta(QosTier.P1_CONTROL, rec.nodeId),
          sessionId: id,
          name: trimmed,
        }),
        { headers: nodeHeaders(rec.nodeId) }
      )
      .then((res) => {
        if (res.session) {
          rec.session = mapProtoSession(res.session, rec.nodeId, (n) => this.normalizeNode(n))
          this.deps.emit()
        }
      })
      .catch((err) => {
        rec.session = { ...rec.session, name: prevName }
        this.deps.emit()
        this.deps.toastError(t(NS, "error.rename", { message: errorMessage(err) }))
      })
  }

  async updateConversations(id: string, change: TerminalConversationChange): Promise<void> {
    if (!this.deps.isConnected()) {
      const msg = t(NS, "error.disconnected")
      this.deps.toastError(msg)
      throw new Error(msg)
    }
    const rec = this.deps.buffer.records.get(id)
    if (!rec) {
      const msg = t(NS, "error.updateConversations", { message: id })
      this.deps.toastError(msg)
      throw new Error(msg)
    }
    const prev = rec.session
    rec.session = { ...rec.session, conversationIds: applyConversationChange(prev.conversationIds, change) }
    this.deps.emit()
    try {
      const res = await this.deps.rpc().updateTerminalConversations(
        create(UpdateTerminalConversationsRequestSchema, {
          meta: makeCmdMeta(QosTier.P1_CONTROL, rec.nodeId),
          sessionId: id,
          addConversationIds: [...(change.add ?? [])],
          removeConversationIds: [...(change.remove ?? [])],
          clear: Boolean(change.clear),
        }),
        { headers: nodeHeaders(rec.nodeId) }
      )
      if (res.session && this.deps.buffer.records.get(id) === rec) {
        rec.session = mapProtoSession(res.session, rec.nodeId, (n) => this.normalizeNode(n))
        this.deps.emit()
      }
    } catch (err) {
      if (this.deps.buffer.records.get(id) === rec) {
        rec.session = { ...rec.session, conversationIds: prev.conversationIds }
        this.deps.emit()
      }
      this.deps.toastError(t(NS, "error.updateConversations", { message: errorMessage(err) }))
      throw err
    }
  }

  async drop(id: string, file: File): Promise<string> {
    if (!this.deps.isConnected()) {
      const msg = t(NS, "error.disconnected")
      this.deps.toastError(msg)
      throw new Error(msg)
    }
    const rec = this.deps.buffer.records.get(id)
    const nodeId = this.normalizeNode(rec?.nodeId)
    try {
      const buf = new Uint8Array(await file.arrayBuffer())
      const res = await this.deps.rpc().dropTerminalFile(
        create(DropTerminalFileRequestSchema, {
          meta: makeCmdMeta(QosTier.P2_THROUGHPUT, nodeId),
          sessionId: id,
          fileName: file.name,
          data: buf,
        }),
        { headers: nodeHeaders(nodeId) }
      )
      return res.savedPath
    } catch (err) {
      this.deps.toastError(t(NS, "error.drop", { message: errorMessage(err) }))
      throw err
    }
  }
}
