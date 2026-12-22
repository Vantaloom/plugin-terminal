import { TerminalSessionsService as TerminalRpcService } from "@vantaloom/contracts"
import { toast } from "@vantaloom/ui/components/sonner"
import { type Context, Service } from "@vantaloom/workbench-kernel"

import { t } from "@vantaloom/plugin-sdk/shared/i18n"

import {
  TERMINAL_SESSIONS_SERVICE,
  type TerminalConversationChange,
  type TerminalCreateOptions,
  type TerminalSession,
  type TerminalSessionsService,
  type TerminalShell,
} from "../api"
import { NS } from "../i18n"
import { TerminalCommandsClient } from "./terminal-commands-client"
import { TerminalShellsStore } from "./terminal-shells-store"
import { type TerminalRpcClient, TerminalStreamBuffer } from "./terminal-stream-buffer"

const EMPTY_SESSIONS: readonly TerminalSession[] = Object.freeze([])

export class TerminalSessionsServiceImpl extends Service implements TerminalSessionsService {
  static provide = TERMINAL_SESSIONS_SERVICE

  private readonly subscriberId = `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
  private readonly listeners = new Set<() => void>()
  private listCache: readonly TerminalSession[] | null = null
  private readonly outdatedNodes = new Set<string>()
  private syncedKey: string | null = null

  private readonly buffer: TerminalStreamBuffer
  private readonly shellsStore: TerminalShellsStore
  private readonly commands: TerminalCommandsClient

  constructor(ctx: Context) {
    super(ctx, TERMINAL_SESSIONS_SERVICE)

    this.buffer = new TerminalStreamBuffer({
      subscriberId: this.subscriberId,
      isConnected: () => this.isLiveV3(),
      isOnlineNode: (nodeId) => this.isOnlineMachine(nodeId),
      normalizeNode: (nodeId) => this.normalizeNode(nodeId),
      rpc: () => this.rpc(),
      emit: () => this.emit(),
      onOutdatedDaemon: (rawNodeId) => {
        const nodeId = this.normalizeNode(rawNodeId)
        if (this.outdatedNodes.has(nodeId)) return
        this.outdatedNodes.add(nodeId)
        toast.error(t(NS, "error.outdatedDaemon"))
      },
    })

    this.shellsStore = new TerminalShellsStore({
      isConnected: () => this.isLiveV3(),
      normalizeNode: (nodeId) => this.normalizeNode(nodeId),
      rpc: () => this.rpc(),
      buffer: this.buffer,
      emit: () => this.emit(),
    })

    this.commands = new TerminalCommandsClient({
      isConnected: () => this.isLiveV3(),
      rpc: () => this.rpc(),
      scheduleRpc: (qos, task) => this.ctx.backend.transport.scheduleRpc(qos, task),
      buffer: this.buffer,
      normalizeNode: (nodeId) => this.normalizeNode(nodeId),
      rootsForConversation: (convId) => this.ctx.workspaceFiles.roots(convId),
      conversationNodeId: (convId) => this.resolveConversationNodeId(convId),
      machineNameForNode: (nodeId) => this.resolveMachineName(nodeId),
      shellsForNode: (nodeId) => this.shells({ id: nodeId }),
      ensureNodeBootstrapped: (nodeId) => this.shellsStore.ensureNodeBootstrapped(nodeId, false),
      recordAudit: (action) => this.ctx.shell.record("terminal", action),
      toastError: (msg) => {
        toast.error(msg)
      },
      emit: () => this.emit(),
    })

    const syncMachines = () => {
      if (!this.isLiveV3()) return
      const activeIds = new Set<string>(["local"])
      for (const nid of this.ctx.machines.onlineRemoteNodeIds()) activeIds.add(nid)
      for (const nid of new Set([...this.shellsStore.nodeIds(), ...this.buffer.nodeIds()])) {
        if (activeIds.has(nid)) continue
        this.shellsStore.dropOfflineNode(nid)
        this.buffer.stopNodeStream(nid)
        if (this.ctx.machines.gone(nid)) this.buffer.forgetNode(nid)
      }
      for (const nid of activeIds) {
        this.shellsStore.ensureNodeBootstrapped(nid, true)
      }
    }

    const syncConn = () => {
      const conn = this.ctx.backend.getConnectionSnapshot()
      if (!conn.connected || conn.wireMode !== "connect-v1") {
        if (this.syncedKey !== null) {
          this.syncedKey = null
          this.shellsStore.clearOnDisconnect()
          this.buffer.stopAllStreams()
          this.emit()
        }
        return
      }
      const key = `${conn.bootId ?? "v3"}:${conn.lastConnectedAtMs ?? 0}`
      if (this.syncedKey === key) return
      if (this.syncedKey !== null) {
        this.buffer.stopAllStreams()
      }
      this.syncedKey = key
      this.shellsStore.clearAllOnReconnect()
      syncMachines()
    }

    const unsubConn = this.ctx.backend.subscribeConnection(syncConn)
    const unsubMachines = this.ctx.machines.subscribe(syncMachines)
    syncMachines()
    syncConn()

    this.ctx.on?.("backend/account-switched", () => {
      this.syncedKey = null
      this.buffer.stopAllStreams()
      this.buffer.records.clear()
      this.shellsStore.clearAllOnReconnect()
      this.outdatedNodes.clear()
      this.emit()
      syncConn()
    })

    this.ctx.effect(
      () => () => {
        unsubConn()
        unsubMachines()
        this.buffer.stopAllStreams()
      },
      "terminalSessions.live"
    )
  }

  private isLiveV3(): boolean {
    const conn = this.ctx.backend.getConnectionSnapshot()
    return conn.connected && conn.wireMode === "connect-v1"
  }

  private normalizeNode(nodeId?: string): string {
    return this.ctx.backend?.normalizeNodeId
      ? this.ctx.backend.normalizeNodeId(nodeId)
      : (nodeId?.trim() || "local")
  }

  private isOnlineMachine(nodeId: string): boolean {
    const clean = this.normalizeNode(nodeId)
    if (clean === "local") return true
    return this.ctx.machines.list().some((m) => !m.isSelf && m.online && this.normalizeNode(m.id) === clean)
  }

  private resolveConversationNodeId(conversationId: string): string {
    if (!conversationId) return "local"
    try {
      const raw =
        this.ctx.conversations?.list?.().find((c) => c.id === conversationId)?.machine ??
        this.ctx.conversations?.get?.(conversationId)?.record?.machine
      return this.normalizeNode(raw)
    } catch {
      return "local"
    }
  }

  private resolveMachineName(nodeId: string): string | undefined {
    const clean = this.normalizeNode(nodeId)
    if (clean === "local") return undefined
    return this.ctx.machines.list().find((m) => !m.isSelf && this.normalizeNode(m.id) === clean)?.name
  }

  private rpc(): TerminalRpcClient {
    return this.ctx.backend.transport.client(TerminalRpcService)
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  private emit(): void {
    this.listCache = null
    for (const fn of [...this.listeners]) fn()
  }

  shells = (machine?: { id: string; os?: string }): readonly TerminalShell[] =>
    this.shellsStore.shells(machine)

  shellsError = (machine?: { id: string }): string => this.shellsStore.shellsError(machine)

  retryShells = (machine?: { id: string }): void => this.shellsStore.retryShells(machine)

  list = (): readonly TerminalSession[] => {
    if (!this.isLiveV3()) return EMPTY_SESSIONS
    if (!this.listCache) {
      this.listCache = [...this.buffer.records.values()].map((r) => r.session)
    }
    return this.listCache
  }

  get = (id: string): TerminalSession | undefined => {
    if (!this.isLiveV3()) return undefined
    return this.buffer.records.get(id)?.session
  }

  create = (conversationId: string, options?: TerminalCreateOptions): TerminalSession =>
    this.commands.create(conversationId, options)

  screen = (id: string): string => {
    if (!this.isLiveV3()) return ""
    const rec = this.buffer.records.get(id)
    if (!rec) return ""
    if (!rec.screenLoaded) {
      void this.buffer.fetchInitialScreen(id)
    }
    return rec.screen
  }

  onOutput = (id: string, listener: (data: string) => void): (() => void) => {
    const rec = this.buffer.records.get(id)
    if (!rec) return () => {}
    rec.listeners.add(listener)
    return () => rec.listeners.delete(listener)
  }

  write = (id: string, data: string): void => this.commands.write(id, data)
  resize = (id: string, cols: number, rows: number): void => this.commands.resize(id, cols, rows)
  restart = (id: string): void => this.commands.restart(id)
  close = (id: string): void => this.commands.close(id)
  rename = (id: string, name: string): void => this.commands.rename(id, name)
  updateConversations = (id: string, change: TerminalConversationChange): Promise<void> =>
    this.commands.updateConversations(id, change)
  drop = (id: string, file: File): Promise<string> => this.commands.drop(id, file)
}
