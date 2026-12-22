import { create } from "@bufbuild/protobuf"
import type { WorkbenchTransport } from "@vantaloom/workbench-kernel"
import {
  AckTerminalOutputRequestSchema,
  CommandMetaSchema,
  GetTerminalScreenRequestSchema,
  NodeTargetSchema,
  QosTier,
  StreamTerminalEventsRequestSchema,
  TerminalEventKind,
  TerminalRunStatus,
  TerminalSessionsService as TerminalRpcService,
  type TerminalSessionInfo,
  type TerminalShellInfo,
} from "@vantaloom/contracts"

import type { TerminalSession, TerminalShell, TerminalStatus } from "../api"

export function createTerminalRpcClient(transport: WorkbenchTransport) {
  return transport.client(TerminalRpcService)
}
export type TerminalRpcClient = ReturnType<typeof createTerminalRpcClient>

export const SCREEN_MAX = 512 * 1024
export const CORPSE_TAIL = "\x1b[?1047l\x1b[0m\x1b[?25h"

export function nodeHeaders(nodeId: string): Record<string, string> | undefined {
  if (!nodeId || nodeId === "local") return undefined
  return { "X-Vantaloom-Node-Id": nodeId }
}

export function makeTarget(nodeId = "local") {
  return create(NodeTargetSchema, { nodeId: nodeId || "local" })
}

export function makeCmdMeta(qos: QosTier = QosTier.P1_CONTROL, nodeId = "local") {
  const id =
    typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
      ? crypto.randomUUID()
      : `pty-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
  return create(CommandMetaSchema, {
    commandId: id,
    qos,
    targetNodeId: nodeId || "local",
    clientSentAtUnixMs: BigInt(Date.now()),
  })
}

export function mapStatus(st: TerminalRunStatus): TerminalStatus {
  switch (st) {
    case TerminalRunStatus.EXITED:
      return "exited"
    case TerminalRunStatus.FAILED:
      return "failed"
    case TerminalRunStatus.LOST:
      return "lost"
    default:
      return "running"
  }
}

export function inferHostOs(cwdHint?: string): "windows" | "linux" | "darwin" {
  if (cwdHint) {
    if (/^[A-Za-z]:/.test(cwdHint) || cwdHint.includes("\\")) return "windows"
    if (cwdHint.startsWith("/Users/")) return "darwin"
    if (cwdHint.startsWith("/")) return "linux"
  }
  if (typeof navigator !== "undefined") {
    const ua = navigator.userAgent.toLowerCase()
    if (ua.includes("mac") || ua.includes("darwin")) return "darwin"
    if (ua.includes("win")) return "windows"
    if (ua.includes("linux")) return "linux"
  }
  return "linux"
}

export function mapOS(os: string, cwdHint?: string): "windows" | "linux" | "darwin" {
  const lower = (os || "").toLowerCase()
  if (lower.startsWith("darwin") || lower.startsWith("mac")) return "darwin"
  if (lower.startsWith("linux")) return "linux"
  if (lower.startsWith("win")) return "windows"
  return inferHostOs(cwdHint)
}

const NO_CONVERSATIONS: readonly string[] = Object.freeze([])

export function mapProtoSession(
  info: TerminalSessionInfo,
  fallbackNodeId = "local",
  normalizeNode?: (nodeId?: string) => string
): TerminalSession {
  const norm = normalizeNode ?? ((id?: string) => id?.trim() || "local")
  const cleanFallback = norm(fallbackNodeId)
  const rawMachine = info.machine?.trim() || ""
  const candidate = !rawMachine || rawMachine === "local" ? cleanFallback : rawMachine
  const cleanMachine = norm(candidate)
  const machine = cleanMachine !== "local" ? cleanMachine : undefined
  return {
    id: info.id,
    conversationIds: info.conversationIds.length > 0 ? [...info.conversationIds] : NO_CONVERSATIONS,
    name: info.name || undefined,
    autoName: info.autoName || info.shell || "shell",
    cwd: info.cwd,
    shell: info.shell,
    machine,
    machineName: info.machineName || undefined,
    command: info.command || undefined,
    firstCommand: info.firstCommand || undefined,
    status: mapStatus(info.status),
    exitCode: info.hasExitCode ? info.exitCode : undefined,
    os: mapOS(info.os, info.cwd),
    generation: info.generation || 1,
  }
}

export function mapShell(s: TerminalShellInfo): TerminalShell {
  return {
    id: s.id,
    label: s.label,
    program: s.program,
  }
}

export interface LiveSessionRecord {
  session: TerminalSession
  nodeId: string
  screen: string
  screenLoaded: boolean
  screenInflight: Promise<void> | null
  decoder: TextDecoder
  encoder: TextEncoder
  listeners: Set<(data: string) => void>
  cols: number
  rows: number
  createdRemote: boolean
  pendingActions: Array<() => void>
  latestOffset: bigint
  ackScheduled: boolean
}

export interface TerminalStreamBufferDeps {
  subscriberId: string
  isConnected: () => boolean
  isOnlineNode?: (nodeId: string) => boolean
  normalizeNode?: (nodeId?: string) => string
  rpc: () => TerminalRpcClient
  emit: () => void
  /**
   * 这台机器上跑着的终端核心比终端归属（L62）还旧：它不报终端的宽高、也不知道终端属于哪些会话（它跨内核重启常驻，
   * 升级后要手动重启一次）。每台机器说一次。
   */
  onOutdatedDaemon?: (nodeId: string) => void
}

/**
 * Manages live PTY session records, 512 KiB screen ring buffers, `getTerminalScreen`
 * hydration (marking `screenLoaded = true` ONLY after RPC success), frame-paced acks,
 * snapshot pruning, and per-node `streamTerminalEvents` streams.
 */
export class TerminalStreamBuffer {
  readonly records = new Map<string, LiveSessionRecord>()
  private readonly streamAborts = new Map<string, AbortController>()
  private readonly reconnectTimers = new Map<string, ReturnType<typeof globalThis.setTimeout>>()
  private readonly deps: TerminalStreamBufferDeps

  constructor(deps: TerminalStreamBufferDeps) {
    this.deps = deps
  }

  private normalizeNode(nodeId?: string): string {
    return this.deps.normalizeNode ? this.deps.normalizeNode(nodeId) : (nodeId?.trim() || "local")
  }

  hasSessionsForNode(nodeId: string): boolean {
    const cleanNode = this.normalizeNode(nodeId)
    for (const rec of this.records.values()) {
      if (rec.nodeId === cleanNode) return true
    }
    return false
  }

  /**
   * 这台机器的事件流要不要一直开着：本机与所有在线的 LoomNet 机器都一直开着（L64 智能体在远端机器上用工具开的终端
   * 也要立刻出现在会话侧边栏，哪怕此前一个终端都没有）；离线机器只在手上还有残留终端记录时才保留。
   */
  keepsStream(nodeId: string): boolean {
    const cleanNode = this.normalizeNode(nodeId)
    return (
      cleanNode === "local" ||
      Boolean(this.deps.isOnlineNode?.(cleanNode)) ||
      this.hasSessionsForNode(cleanNode)
    )
  }

  stopNodeStream(nodeId: string): void {
    const cleanNode = this.normalizeNode(nodeId)
    const timer = this.reconnectTimers.get(cleanNode)
    if (timer !== undefined) {
      clearTimeout(timer)
      this.reconnectTimers.delete(cleanNode)
    }
    const ctrl = this.streamAborts.get(cleanNode)
    if (ctrl) {
      this.streamAborts.delete(cleanNode)
      ctrl.abort()
    }
  }

  nodeIds(): string[] {
    return [...this.streamAborts.keys(), ...this.reconnectTimers.keys(), ...[...this.records.values()].map((rec) => rec.nodeId)]
  }

  /** 这台机器不在了：它的终端从列表里拿掉。 */
  forgetNode(cleanNode: string): void {
    let removed = false
    for (const [id, rec] of this.records) {
      if (rec.nodeId === cleanNode && this.records.delete(id)) removed = true
    }
    if (removed) this.deps.emit()
  }

  stopAllStreams(): void {
    for (const timer of this.reconnectTimers.values()) {
      clearTimeout(timer)
    }
    this.reconnectTimers.clear()
    for (const ctrl of this.streamAborts.values()) {
      ctrl.abort()
    }
    this.streamAborts.clear()
  }

  ensureNodeStream(nodeId = "local"): void {
    const cleanNode = this.normalizeNode(nodeId)
    if (this.streamAborts.has(cleanNode) || !this.deps.isConnected()) return
    const timer = this.reconnectTimers.get(cleanNode)
    if (timer !== undefined) {
      clearTimeout(timer)
      this.reconnectTimers.delete(cleanNode)
    }

    const ac = new AbortController()
    this.streamAborts.set(cleanNode, ac)

    void (async () => {
      try {
        const stream = this.deps.rpc().streamTerminalEvents(
          create(StreamTerminalEventsRequestSchema, {
            target: makeTarget(cleanNode),
            subscriberId: this.deps.subscriberId,
          }),
          {
            signal: ac.signal,
            headers: nodeHeaders(cleanNode),
          }
        )
        for await (const msg of stream) {
          if (ac.signal.aborted) return
          switch (msg.kind) {
            case TerminalEventKind.SNAPSHOT:
              this.applySnapshot(cleanNode, msg.snapshot)
              break
            case TerminalEventKind.SESSION_UPSERT:
              if (msg.session) this.upsertSession(cleanNode, msg.session)
              break
            case TerminalEventKind.SESSION_REMOVED: {
              const remId = msg.removedSessionId
              const cur = remId ? this.records.get(remId) : undefined
              if (remId && cur && cur.nodeId === cleanNode && this.records.delete(remId)) {
                this.deps.emit()
                if (!this.keepsStream(cleanNode)) {
                  this.stopNodeStream(cleanNode)
                  return
                }
              }
              break
            }
            case TerminalEventKind.OUTPUT:
              if (msg.outputSessionId && msg.outputChunk.byteLength > 0) {
                this.handleOutputChunk(msg.outputSessionId, msg.outputChunk, msg.endOffset, cleanNode)
              }
              break
          }
        }
      } catch {
        // Reconnect scheduled in finally when still connected and node has sessions
      } finally {
        if (this.streamAborts.get(cleanNode) === ac) {
          this.streamAborts.delete(cleanNode)
          if (!ac.signal.aborted && this.deps.isConnected() && this.keepsStream(cleanNode)) {
            const t = globalThis.setTimeout(() => {
              this.reconnectTimers.delete(cleanNode)
              this.ensureNodeStream(cleanNode)
            }, 600)
            this.reconnectTimers.set(cleanNode, t)
          }
        }
      }
    })()
  }

  /**
   * Synchronizes `this.records` for `nodeId` with an authoritative server snapshot,
   * pruning any previously synced sessions that were deleted on the server while
   * preserving optimistic `!rec.createdRemote` sessions still being created.
   */
  applySnapshot(nodeId: string, list: readonly TerminalSessionInfo[]): void {
    const cleanNode = this.normalizeNode(nodeId)
    const incomingIds = new Set(list.map((s) => s.id))

    for (const [id, rec] of [...this.records.entries()]) {
      if (rec.nodeId === cleanNode && rec.createdRemote && !incomingIds.has(id)) {
        this.records.delete(id)
      }
    }

    for (const info of list) {
      this.upsertSession(cleanNode, info, false)
      const rec = this.records.get(info.id)
      if (rec && !rec.screen && !rec.screenLoaded) {
        void this.fetchInitialScreen(info.id)
      }
    }
    this.deps.emit()
  }

  upsertSession(nodeId: string, info: TerminalSessionInfo, shouldEmit = true): void {
    const cleanNode = this.normalizeNode(nodeId)
    const mapped = mapProtoSession(info, cleanNode, (id) => this.normalizeNode(id))
    const existing = this.records.get(info.id)
    if (!existing) {
      this.records.set(info.id, {
        session: mapped,
        nodeId: cleanNode,
        screen: "",
        screenLoaded: false,
        screenInflight: null,
        decoder: new TextDecoder("utf-8", { fatal: false }),
        encoder: new TextEncoder(),
        listeners: new Set(),
        cols: 80,
        rows: 24,
        createdRemote: true,
        pendingActions: [],
        latestOffset: 0n,
        ackScheduled: false,
      })
    } else if (existing.nodeId === cleanNode) {
      existing.session = mapped
      existing.nodeId = cleanNode
      existing.createdRemote = true
    }
    if (shouldEmit) this.deps.emit()
  }

  fetchInitialScreen(sessionId: string): Promise<void> {
    const rec = this.records.get(sessionId)
    if (!rec || rec.screenLoaded || !this.deps.isConnected()) return Promise.resolve()
    if (rec.screenInflight) return rec.screenInflight

    const p = (async () => {
      try {
        const res = await this.deps.rpc().getTerminalScreen(
          create(GetTerminalScreenRequestSchema, {
            target: makeTarget(rec.nodeId),
            sessionId,
          }),
          { headers: nodeHeaders(rec.nodeId) }
        )
        // Only mark screenLoaded = true AFTER getTerminalScreen succeeds!
        rec.screenLoaded = true
        if (res.exists && res.cols === 0) this.deps.onOutdatedDaemon?.(rec.nodeId)
        if (!res.exists || res.screen.byteLength === 0) return
        if (res.writeOffset > rec.latestOffset) {
          rec.latestOffset = res.writeOffset
        }
        const text = new TextDecoder("utf-8", { fatal: false }).decode(res.screen)
        if (!rec.screen) {
          rec.screen = text
          for (const fn of [...rec.listeners]) fn(text)
        }
      } catch {
        // Leave rec.screenLoaded = false so subsequent screen(id) calls can retry
      }
    })().finally(() => {
      if (rec.screenInflight === p) {
        rec.screenInflight = null
      }
    })

    rec.screenInflight = p
    return p
  }

  handleOutputChunk(sessionId: string, chunk: Uint8Array, endOffset: bigint, expectedNodeId?: string): void {
    const rec = this.records.get(sessionId)
    if (!rec || chunk.byteLength === 0) return
    if (expectedNodeId && rec.nodeId !== expectedNodeId) return
    rec.screenLoaded = true
    const text = rec.decoder.decode(chunk, { stream: true })
    if (text) {
      let nextScreen = rec.screen + text
      if (nextScreen.length > SCREEN_MAX) {
        nextScreen = `\x1bc${nextScreen.slice(nextScreen.length - SCREEN_MAX)}`
      }
      rec.screen = nextScreen
      for (const fn of [...rec.listeners]) fn(text)
    }

    if (endOffset > rec.latestOffset) {
      rec.latestOffset = endOffset
    }
    if (!rec.ackScheduled) {
      rec.ackScheduled = true
      const flushAck = () => {
        rec.ackScheduled = false
        if (!this.deps.isConnected()) return
        void this.deps
          .rpc()
          .ackTerminalOutput(
            create(AckTerminalOutputRequestSchema, {
              target: makeTarget(rec.nodeId),
              sessionId,
              subscriberId: this.deps.subscriberId,
              ackedOffset: rec.latestOffset,
            }),
            { headers: nodeHeaders(rec.nodeId) }
          )
          .catch(() => {})
      }
      if (typeof window !== "undefined" && typeof window.requestAnimationFrame === "function") {
        window.requestAnimationFrame(flushAck)
      } else {
        setTimeout(flushAck, 16)
      }
    }
  }
}
