// 终端归属的三个弹窗（L62），由主画布上的一个挂载点画（index.tsx：SHELL_SLOTS.stageOverlay）：
//   · 分给会话：用户终端拖进「智能体终端」时选一个会话；
//   · 终端所属会话：右键终端——看它在哪些会话里，再加会话；
//   · 删会话前：会话名下还开着终端时，选「移出为用户级终端」/「关闭这些终端」/ 取消。

import * as React from "react"
import { MessageSquareIcon, SquareTerminalIcon } from "lucide-react"

import { Button } from "@vantaloom/ui/components/button"
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@vantaloom/ui/components/dialog"
import { cn } from "@vantaloom/ui/lib/utils"

import { useConversationList } from "@vantaloom/plugin-sdk/plugins/conversation-data/api"
import { isLive, terminalName, useTerminalSessions } from "../sessions/api"
import { ChunkedRows } from "@vantaloom/plugin-sdk/shared/chunked-rows"
import { EmptyState } from "@vantaloom/plugin-sdk/shared/empty-state"
import { SearchField } from "@vantaloom/plugin-sdk/shared/gallery"
import { useT } from "@vantaloom/plugin-sdk/shared/i18n"

import { NS } from "./i18n"
import { type DeleteTerminalsChoice, type PickableConversation, pickableConversations } from "./terminal-ownership"
import { baseName } from "./tree-filters"
import { useTerminals } from "./terminals"

type DialogState =
  | { kind: "assign"; sessionIds: readonly string[] }
  | { kind: "members"; sessionId: string }
  | {
      kind: "delete"
      conversationId: string
      sessionIds: readonly string[]
      resolve: (choice: DeleteTerminalsChoice) => void
    }
  | null

let state: DialogState = null
const listeners = new Set<() => void>()

function setState(next: DialogState): void {
  state = next
  for (const fn of listeners) fn()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** 用户终端拖进「智能体终端」：弹窗选分给哪个会话。 */
export function openAssignDialog(sessionIds: readonly string[]): void {
  if (sessionIds.length > 0) setState({ kind: "assign", sessionIds })
}

/** 右键「终端所属会话」。 */
export function openMembersDialog(sessionId: string): void {
  setState({ kind: "members", sessionId })
}

/** 删会话前问一句；关掉弹窗 = 取消。 */
export function askDeleteTerminals(conversationId: string, sessionIds: readonly string[]): Promise<DeleteTerminalsChoice> {
  if (state?.kind === "delete") state.resolve("cancel")
  return new Promise((resolve) => setState({ kind: "delete", conversationId, sessionIds, resolve }))
}

/** 插件停用时收起（等着的删除当取消）。 */
export function closeTerminalStationDialogs(): void {
  if (state?.kind === "delete") state.resolve("cancel")
  setState(null)
}

export function TerminalStationDialogs() {
  const current = React.useSyncExternalStore(subscribe, () => state, () => null)
  return (
    <>
      <AssignDialog state={current?.kind === "assign" ? current : null} />
      <MembersDialog state={current?.kind === "members" ? current : null} />
      <DeleteTerminalsDialog state={current?.kind === "delete" ? current : null} />
    </>
  )
}

function ConversationRow({
  record,
  onPick,
  className,
}: {
  record: PickableConversation
  onPick?: () => void
  className?: string
}) {
  const content = (
    <>
      <MessageSquareIcon className="size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1 truncate contain-inline-size">{record.title}</span>
      {record.projectTitle ? (
        <span className="max-w-40 shrink-0 truncate text-label text-muted-foreground">{record.projectTitle}</span>
      ) : null}
    </>
  )
  const base = "flex h-8 w-full min-w-0 items-center gap-2.5 rounded-lg px-2.5 text-left text-body"
  if (!onPick) return <div className={cn(base, "text-foreground", className)}>{content}</div>
  return (
    <button
      type="button"
      onClick={onPick}
      className={cn(
        base,
        "text-foreground/85 outline-none transition-colors duration-150 hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40",
        className
      )}
    >
      {content}
    </button>
  )
}

/** 全部会话（排除 exclude），可按名字筛；点一个调 onPick。 */
function ConversationPicker({
  exclude,
  targetMachine,
  onPick,
}: {
  exclude: ReadonlySet<string>
  targetMachine?: string | null
  onPick: (record: PickableConversation) => void
}) {
  const _t = useT(NS)
  const records = useConversationList()
  const [query, setQuery] = React.useState("")
  const items = React.useMemo(
    () => pickableConversations(records, query, exclude, targetMachine),
    [exclude, query, records, targetMachine]
  )
  return (
    <div className="flex min-h-0 flex-col gap-2">
      <SearchField value={query} onChange={setQuery} autoFocus placeholder={_t("dialog.search")} />
      {items.length === 0 ? (
        <EmptyState compact description={query.trim() ? _t("dialog.noMatches") : _t("dialog.noConversations")} className="min-h-24" />
      ) : (
        <ChunkedRows
          items={items}
          rowEstimate={32}
          className="flex flex-col"
          render={(record) => <ConversationRow key={record.id} record={record} onPick={() => onPick(record)} />}
        />
      )}
    </div>
  )
}

function AssignDialog({ state: s }: { state: Extract<DialogState, { kind: "assign" }> | null }) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const terminals = useTerminals()
  const none = React.useMemo(() => new Set<string>(), [])
  const targetMachine = React.useMemo<string | null | undefined>(() => {
    if (!s) return undefined
    const matched = terminals.filter((t) => s.sessionIds.includes(t.id))
    if (matched.length === 0) return undefined
    const machines = new Set(matched.map((t) => (t.machine && t.machine !== "local" ? t.machine : "local")))
    return machines.size === 1 ? [...machines][0]! : null
  }, [s, terminals])
  return (
    <Dialog open={Boolean(s)} onOpenChange={(open) => !open && setState(null)}>
      <DialogContent aria-describedby={undefined} className="h-[min(34rem,calc(100svh-4rem))] max-w-md">
        <DialogHeader>
          <DialogTitle>{_t("dialog.assignTitle")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          {s ? (
            <ConversationPicker
              exclude={none}
              targetMachine={targetMachine}
              onPick={(record) => {
                setState(null)
                for (const id of s.sessionIds) {
                  void service.updateConversations(id, { add: [record.id] }).catch(() => {})
                }
              }}
            />
          ) : null}
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => setState(null)}>
            {_t("dialog.cancel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function MembersDialog({ state: s }: { state: Extract<DialogState, { kind: "members" }> | null }) {
  const _t = useT(NS)
  const service = useTerminalSessions()
  const terminals = useTerminals()
  const records = useConversationList()
  const session = s ? terminals.find((t) => t.id === s.sessionId) : undefined
  const memberIds = React.useMemo(() => new Set(session?.conversationIds ?? []), [session?.conversationIds])
  const members = React.useMemo(
    () =>
      (session?.conversationIds ?? []).map(
        (id): PickableConversation => records.find((r) => r.id === id) ?? { id, title: id }
      ),
    [records, session?.conversationIds]
  )
  // 终端在弹窗开着时没了（别处关掉）：弹窗跟着收起。
  React.useEffect(() => {
    if (s && !session) setState(null)
  }, [s, session])
  return (
    <Dialog open={Boolean(s && session)} onOpenChange={(open) => !open && setState(null)}>
      <DialogContent aria-describedby={undefined} className="h-[min(38rem,calc(100svh-4rem))] max-w-md">
        <DialogHeader>
          <DialogTitle>{_t("dialog.membersTitle")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          {session ? (
            <>
              <section className="flex flex-col gap-1">
                <h3 className="flex items-center gap-2 px-2.5 text-label text-muted-foreground">
                  <SquareTerminalIcon className="size-3.5" />
                  <span className="min-w-0 truncate">{terminalName(session)}</span>
                </h3>
                {members.length === 0 ? (
                  <EmptyState compact description={_t("dialog.noMembers")} className="min-h-16" />
                ) : (
                  members.map((record) => <ConversationRow key={record.id} record={record} />)
                )}
              </section>
              <section className="flex min-h-0 flex-col gap-1.5 border-t border-border pt-3">
                <h3 className="px-2.5 text-label text-muted-foreground">{_t("dialog.add")}</h3>
                <ConversationPicker
                  exclude={memberIds}
                  targetMachine={session.machine || "local"}
                  onPick={(record) => void service.updateConversations(session.id, { add: [record.id] }).catch(() => {})}
                />
              </section>
            </>
          ) : null}
        </DialogBody>
        <DialogFooter>
          <Button type="button" onClick={() => setState(null)}>
            {_t("dialog.done")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function DeleteTerminalsDialog({ state: s }: { state: Extract<DialogState, { kind: "delete" }> | null }) {
  const _t = useT(NS)
  const terminals = useTerminals()
  const records = useConversationList()
  const title = s ? (records.find((r) => r.id === s.conversationId)?.title ?? s.conversationId) : ""
  const listed = s ? terminals.filter((t) => s.sessionIds.includes(t.id)) : []
  const answer = (choice: DeleteTerminalsChoice) => {
    if (!s) return
    setState(null)
    s.resolve(choice)
  }
  return (
    <Dialog open={Boolean(s)} onOpenChange={(open) => !open && answer("cancel")}>
      <DialogContent aria-describedby={undefined} className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{_t("delete.title", { title })}</DialogTitle>
        </DialogHeader>
        <DialogBody className="gap-1">
          <h3 className="px-2.5 pb-1 text-label text-muted-foreground">{_t("delete.terminals", { count: listed.length })}</h3>
          {listed.map((session) => (
            <div key={session.id} className="flex h-8 min-w-0 items-center gap-2.5 rounded-lg px-2.5 text-body">
              <span
                className={cn(
                  "size-1.5 shrink-0 rounded-full",
                  isLive(session.status) ? "bg-success" : "border border-muted-foreground/60"
                )}
              />
              <span className="min-w-0 flex-1 truncate contain-inline-size">{terminalName(session)}</span>
              <span className="max-w-48 shrink-0 truncate font-mono text-label text-muted-foreground">
                {baseName(session.cwd)}
              </span>
            </div>
          ))}
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => answer("cancel")}>
            {_t("dialog.cancel")}
          </Button>
          <Button type="button" variant="outline" onClick={() => answer("move-out")}>
            {_t("delete.moveOut")}
          </Button>
          <Button type="button" variant="destructive" onClick={() => answer("close")}>
            {_t("delete.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
