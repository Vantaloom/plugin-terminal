import {
  PanelBottomIcon,
  PanelLeftIcon,
  PanelRightIcon,
  PanelTopIcon,
} from "lucide-react"
import type { Context } from "@vantaloom/workbench-kernel"

import { cn } from "@vantaloom/ui/lib/utils"
import type { DropTargetEntry } from "@vantaloom/plugin-sdk/plugins/drag-drop/extension-points"
import { t } from "@vantaloom/plugin-sdk/shared/i18n"
import { isPointInRect, measureMatchedStageRadii, type RectBox, toRectBox } from "@vantaloom/plugin-sdk/shared/workbench-drag"
import { computeQuadrantSplitSide, computeSplitPreviewRect, type SplitSide } from "../split-tree"

import {
  TERMINAL_EVENTS,
  TERMINAL_HOST_DROP_ATTR,
  TERMINAL_PANE_DROP_ATTR,
  TERMINAL_SPLIT_DROP_TARGET_ID,
} from "./extension-points"
import { NS } from "./i18n"

export interface TerminalCandidateFrame {
  hostId: string
  paneSessionId: string
  rect: RectBox
  borderRadius: string
}

export interface TerminalSplitDropData {
  hostId: string
  paneSessionId: string
  side: SplitSide
  zoneRect: RectBox
  borderRadius: string
}

function SplitDirectionIcon({ side }: { side: SplitSide }) {
  switch (side) {
    case "left":
      return <PanelLeftIcon className="size-3.5" />
    case "right":
      return <PanelRightIcon className="size-3.5" />
    case "top":
      return <PanelTopIcon className="size-3.5" />
    case "bottom":
      return <PanelBottomIcon className="size-3.5" />
  }
}

function splitBadgeLabel(side: SplitSide): string {
  switch (side) {
    case "left":
      return t(NS, "split.badgeLeft")
    case "right":
      return t(NS, "split.badgeRight")
    case "top":
      return t(NS, "split.badgeTop")
    case "bottom":
      return t(NS, "split.badgeBottom")
  }
}

function normalizeTerminalMachine(machine?: string): string {
  return machine && machine !== "local" ? machine : "local"
}

function collectTerminalCandidates(
  ctx: Context,
  draggedIds: readonly string[] | undefined
): TerminalCandidateFrame[] {
  if (typeof document === "undefined" || !draggedIds || draggedIds.length === 0) return []

  const frames: TerminalCandidateFrame[] = []
  const hosts = document.querySelectorAll<HTMLElement>(`[${TERMINAL_HOST_DROP_ATTR}]`)
  for (const host of hosts) {
    const hRect = host.getBoundingClientRect()
    if (hRect.width < 40 || hRect.height < 40) continue
    const hStyle = window.getComputedStyle(host)
    if (hStyle.visibility === "hidden" || hStyle.display === "none") continue
    if (host.closest("[inert]")) continue
    const hostId = host.getAttribute(TERMINAL_HOST_DROP_ATTR) ?? ""
    if (!hostId) continue

    const panes = host.querySelectorAll<HTMLElement>(`[${TERMINAL_PANE_DROP_ATTR}]`)
    const totalPanes = panes.length
    for (const pane of panes) {
      const paneSessionId = pane.getAttribute(TERMINAL_PANE_DROP_ATTR) ?? ""
      if (!paneSessionId) continue
      if (totalPanes === 1 && draggedIds.length === 1 && draggedIds[0] === paneSessionId) {
        continue
      }
      if (draggedIds.length > 1 && draggedIds.includes(paneSessionId)) {
        continue
      }
      if (hostId.startsWith("tab:") && ctx.terminalSessions) {
        const paneSession = ctx.terminalSessions.get(paneSessionId)
        if (paneSession) {
          const targetMachine = normalizeTerminalMachine(paneSession.machine)
          const sameMachine = draggedIds.every((id) => {
            const dragged = ctx.terminalSessions.get(id)
            return Boolean(dragged && normalizeTerminalMachine(dragged.machine) === targetMachine)
          })
          if (!sameMachine) continue
        }
      }
      const pRect = toRectBox(pane.getBoundingClientRect())
      if (pRect.width < 32 || pRect.height < 32) continue
      frames.push({
        hostId,
        paneSessionId,
        rect: pRect,
        borderRadius: measureMatchedStageRadii(pRect, pane),
      })
    }
  }
  return frames
}

export function terminalSplitDropTarget(
  ctx: Context
): DropTargetEntry<TerminalSplitDropData, readonly TerminalCandidateFrame[]> {
  return {
    id: TERMINAL_SPLIT_DROP_TARGET_ID,
    order: 30,
    accepts: (item) => Boolean(item.terminalSplitSessionIds && item.terminalSplitSessionIds.length > 0),
    prepare: (item) => {
      const frames = collectTerminalCandidates(ctx, item.terminalSplitSessionIds)
      const signature = frames
        .map(
          (f) =>
            `${f.hostId}:${f.paneSessionId}:${Math.round(f.rect.left)},${Math.round(f.rect.top)},${Math.round(f.rect.width)},${Math.round(f.rect.height)}`
        )
        .join("|")
      return { state: frames, signature }
    },
    hitTest: (clientX, clientY, _item, candidates) => {
      if (!candidates || candidates.length === 0) return null
      for (let i = candidates.length - 1; i >= 0; i--) {
        const cand = candidates[i]!
        if (isPointInRect(clientX, clientY, cand.rect, 0, 0)) {
          const side = computeQuadrantSplitSide(clientX, clientY, cand.rect)
          const zoneRect = computeSplitPreviewRect(cand.rect, side)
          const hostEl =
            typeof document !== "undefined"
              ? document.querySelector<HTMLElement>(
                  `[${TERMINAL_HOST_DROP_ATTR}="${CSS.escape(cand.hostId)}"]`
                )
              : null
          const borderRadius = measureMatchedStageRadii(zoneRect, hostEl)
          return {
            key: `terminal-split:${cand.hostId}:${cand.paneSessionId}:${side}`,
            data: {
              hostId: cand.hostId,
              paneSessionId: cand.paneSessionId,
              side,
              zoneRect,
              borderRadius,
            },
            ghost: { kind: "accept" },
          }
        }
      }
      return null
    },
    drop: (item, data) => {
      if (!item.terminalSplitSessionIds || item.terminalSplitSessionIds.length === 0) return
      ctx.emit(TERMINAL_EVENTS.splitInto, {
        hostId: data.hostId,
        paneSessionId: data.paneSessionId,
        addedSessionIds: item.terminalSplitSessionIds,
        side: data.side,
      })
    },
    badge: (_item, data) => ({
      icon: <SplitDirectionIcon side={data.side} />,
      label: splitBadgeLabel(data.side),
    }),
    renderDecorations: ({ prepared, activeHit }) => {
      const candidates = prepared ?? []
      const activeSplit = activeHit?.data ?? null
      return (
        <>
          {candidates.map((cand) => {
            const isHoveredPane =
              activeSplit &&
              activeSplit.hostId === cand.hostId &&
              activeSplit.paneSessionId === cand.paneSessionId
            return (
              <div
                key={`${cand.hostId}:${cand.paneSessionId}`}
                aria-hidden
                style={{
                  left: cand.rect.left,
                  top: cand.rect.top,
                  width: cand.rect.width,
                  height: cand.rect.height,
                  borderRadius: cand.borderRadius,
                }}
                className={cn(
                  "pointer-events-none fixed z-(--z-drag) transition-[border-color,background-color] duration-150",
                  isHoveredPane
                    ? "border border-info/55 bg-info/[0.02]"
                    : "border-2 border-dashed border-info/40 bg-info/[0.025]"
                )}
              />
            )
          })}
          {activeSplit ? (
            <div
              aria-hidden
              style={{
                left: activeSplit.zoneRect.left,
                top: activeSplit.zoneRect.top,
                width: activeSplit.zoneRect.width,
                height: activeSplit.zoneRect.height,
                borderRadius: activeSplit.borderRadius,
              }}
              className="pointer-events-none fixed z-(--z-drag) flex items-center justify-center border-2 border-info bg-info/[0.09] backdrop-blur-[0.5px] transition-[left,top,width,height,border-radius] duration-150 ease-out"
            >
              <span className="flex items-center gap-1.5 rounded-xl border border-info/50 bg-popover/95 px-3 py-1.5 text-label font-medium text-info-ink shadow-float">
                <SplitDirectionIcon side={activeSplit.side} />
                <span>{splitBadgeLabel(activeSplit.side)}</span>
              </span>
            </div>
          ) : null}
        </>
      )
    },
  }
}
