import { create } from "@bufbuild/protobuf"
import { ListShellsRequestSchema, ListTerminalSessionsRequestSchema } from "@vantaloom/contracts"

import type { TerminalShell } from "../api"
import {
  makeTarget,
  mapShell,
  nodeHeaders,
  type TerminalRpcClient,
  type TerminalStreamBuffer,
} from "./terminal-stream-buffer"

const EMPTY_SHELLS: readonly TerminalShell[] = Object.freeze([])

function shellsFailureMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err)
  return raw.replace(/^\[[a-z_]+\]\s*/, "").trim() || raw
}

export interface TerminalShellsStoreDeps {
  isConnected: () => boolean
  normalizeNode: (nodeId?: string) => string
  rpc: () => TerminalRpcClient
  buffer: TerminalStreamBuffer
  emit: () => void
}

/**
 * Pure JSX-free per-node shell discovery & node bootstrap state for `TerminalSessionsService`.
 * Normalizes `machine.id` via `normalizeNode` so canonical self `node-<12hex>` IDs
 * resolve cleanly to `"local"` across `shells()`, `shellsError()`, `retryShells()`, and `bootstrapNode()`.
 */
export class TerminalShellsStore {
  private readonly deps: TerminalShellsStoreDeps
  private readonly shellsByNode = new Map<string, readonly TerminalShell[]>()
  private readonly inflightShells = new Map<string, Promise<void>>()
  private readonly bootstrappedNodes = new Set<string>()
  private readonly inflightBootstrap = new Map<string, Promise<void>>()
  private readonly failedShellNodes = new Map<string, string>()

  constructor(deps: TerminalShellsStoreDeps) {
    this.deps = deps
  }

  clearOnDisconnect(): void {
    this.bootstrappedNodes.clear()
  }

  clearAllOnReconnect(): void {
    this.bootstrappedNodes.clear()
    this.shellsByNode.clear()
    this.failedShellNodes.clear()
  }

  dropOfflineNode(nodeId: string): void {
    const clean = this.deps.normalizeNode(nodeId)
    if (clean === "local") return
    this.bootstrappedNodes.delete(clean)
    this.failedShellNodes.delete(clean)
  }

  nodeIds(): string[] {
    return [...this.bootstrappedNodes, ...this.failedShellNodes.keys()]
  }

  ensureNodeBootstrapped(nodeId: string, clearFailure = false): void {
    if (!this.deps.isConnected()) return
    const clean = this.deps.normalizeNode(nodeId)
    if (!this.bootstrappedNodes.has(clean) && !this.inflightBootstrap.has(clean)) {
      if (clearFailure) this.failedShellNodes.delete(clean)
      void this.bootstrapNode(clean)
    }
  }

  fetchNodeShells(nodeId: string): Promise<void> {
    const cleanNode = this.deps.normalizeNode(nodeId)
    const existing = this.inflightShells.get(cleanNode)
    if (existing) return existing

    const p = (async () => {
      try {
        const res = await this.deps.rpc().listShells(
          create(ListShellsRequestSchema, { target: makeTarget(cleanNode) }),
          { headers: nodeHeaders(cleanNode) }
        )
        this.failedShellNodes.delete(cleanNode)
        this.shellsByNode.set(cleanNode, res.shells.length > 0 ? res.shells.map(mapShell) : EMPTY_SHELLS)
        this.deps.emit()
      } catch (err) {
        this.failedShellNodes.set(cleanNode, shellsFailureMessage(err))
        this.deps.emit()
      }
    })().finally(() => {
      if (this.inflightShells.get(cleanNode) === p) this.inflightShells.delete(cleanNode)
    })

    this.inflightShells.set(cleanNode, p)
    return p
  }

  bootstrapNode(nodeId: string): Promise<void> {
    const cleanNode = this.deps.normalizeNode(nodeId)
    const existing = this.inflightBootstrap.get(cleanNode)
    if (existing) return existing

    const p = (async () => {
      try {
        const [shellsRes, sessionsRes] = await Promise.all([
          this.deps.rpc().listShells(
            create(ListShellsRequestSchema, { target: makeTarget(cleanNode) }),
            { headers: nodeHeaders(cleanNode) }
          ),
          this.deps.rpc().listTerminalSessions(
            create(ListTerminalSessionsRequestSchema, { target: makeTarget(cleanNode) }),
            { headers: nodeHeaders(cleanNode) }
          ),
        ])
        this.bootstrappedNodes.add(cleanNode)
        this.failedShellNodes.delete(cleanNode)
        this.shellsByNode.set(
          cleanNode,
          shellsRes.shells.length > 0 ? shellsRes.shells.map(mapShell) : EMPTY_SHELLS
        )
        this.deps.buffer.applySnapshot(cleanNode, sessionsRes.sessions)
        if (this.deps.buffer.keepsStream(cleanNode)) {
          this.deps.buffer.ensureNodeStream(cleanNode)
        }
      } catch (err) {
        this.failedShellNodes.set(cleanNode, shellsFailureMessage(err))
        this.deps.emit()
      }
    })().finally(() => {
      if (this.inflightBootstrap.get(cleanNode) === p) this.inflightBootstrap.delete(cleanNode)
    })

    this.inflightBootstrap.set(cleanNode, p)
    return p
  }

  shells(machine?: { id: string; os?: string }): readonly TerminalShell[] {
    if (!this.deps.isConnected()) return EMPTY_SHELLS
    const nodeId = this.deps.normalizeNode(machine?.id)
    if (
      !this.bootstrappedNodes.has(nodeId) &&
      !this.inflightBootstrap.has(nodeId) &&
      !this.failedShellNodes.has(nodeId)
    ) {
      void this.bootstrapNode(nodeId)
    }
    const cached = this.shellsByNode.get(nodeId)
    if (cached !== undefined) return cached
    if (
      this.bootstrappedNodes.has(nodeId) &&
      !this.inflightShells.has(nodeId) &&
      !this.failedShellNodes.has(nodeId)
    ) {
      void this.fetchNodeShells(nodeId)
    }
    return EMPTY_SHELLS
  }

  shellsError(machine?: { id: string }): string {
    if (!this.deps.isConnected()) return ""
    return this.failedShellNodes.get(this.deps.normalizeNode(machine?.id)) ?? ""
  }

  retryShells(machine?: { id: string }): void {
    if (!this.deps.isConnected()) return
    const nodeId = this.deps.normalizeNode(machine?.id)
    if (!this.failedShellNodes.delete(nodeId)) return
    this.deps.emit()
    if (this.bootstrappedNodes.has(nodeId)) void this.fetchNodeShells(nodeId)
    else void this.bootstrapNode(nodeId)
  }
}
