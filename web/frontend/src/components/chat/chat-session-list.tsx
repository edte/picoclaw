import {
  IconCheck,
  IconDots,
  IconMessage,
  IconMicrophone,
  IconPencil,
  IconPin,
  IconPinnedOff,
  IconPlus,
  IconSearch,
  IconTrash,
  IconX,
} from "@tabler/icons-react"
import { useQueryClient } from "@tanstack/react-query"
import dayjs from "dayjs"
import { useAtom } from "jotai"
import { useEffect, useMemo, useRef, useState, useTransition } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type SessionSourceFilter,
  type SessionSummary,
  deleteSession,
  updateSession,
} from "@/api/sessions"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  SidebarMenu,
  SidebarMenuAction,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { usePicoChat } from "@/hooks/use-pico-chat"
import {
  sessionHistoryQueryKey,
  useSessionEvents,
  useSessionHistory,
} from "@/hooks/use-session-history"
import {
  activeVoiceArchiveAtom,
  followVoiceSessionsAtom,
} from "@/store/chat"

type SessionGroupKey = "pinned" | "today" | "yesterday" | "earlier"

function groupSessions(sessions: SessionSummary[]) {
  const now = dayjs()
  const yesterday = now.subtract(1, "day")
  const buckets: Record<SessionGroupKey, SessionSummary[]> = {
    pinned: [],
    today: [],
    yesterday: [],
    earlier: [],
  }

  for (const session of sessions) {
    if (session.pinned) {
      buckets.pinned.push(session)
      continue
    }
    const updated = dayjs(session.updated)
    if (updated.isValid() && updated.isSame(now, "day")) {
      buckets.today.push(session)
    } else if (updated.isValid() && updated.isSame(yesterday, "day")) {
      buckets.yesterday.push(session)
    } else {
      buckets.earlier.push(session)
    }
  }

  const order: SessionGroupKey[] = ["pinned", "today", "yesterday", "earlier"]
  return order
    .filter((key) => buckets[key].length > 0)
    .map((key) => ({ key, items: buckets[key] }))
}

export function ChatSessionList({ onNavigate }: { onNavigate: () => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [searchQuery, setSearchQuery] = useState("")
  const [sourceFilter, setSourceFilter] = useState<SessionSourceFilter>("all")
  const [editingId, setEditingId] = useState<string | null>(null)
  const [editingTitle, setEditingTitle] = useState("")
  const [followVoice, setFollowVoice] = useAtom(followVoiceSessionsAtom)

  const { history, sessions } = useSessionHistory({
    query: searchQuery,
    source: sourceFilter,
  })
  const {
    activeSessionId,
    isTyping,
    newChat,
    switchSession,
    refreshSession,
  } = usePicoChat()
  const [archive, setArchive] = useAtom(activeVoiceArchiveAtom)
  const [isNavigating, startNavigation] = useTransition()
  const wasTyping = useRef(false)
  const renameInputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (wasTyping.current && !isTyping) {
      void queryClient.invalidateQueries({ queryKey: sessionHistoryQueryKey })
    }
    wasTyping.current = isTyping
  }, [isTyping, queryClient])

  useEffect(() => {
    if (editingId) {
      renameInputRef.current?.focus()
      renameInputRef.current?.select()
    }
  }, [editingId])

  useSessionEvents({
    followVoice,
    activeSessionId,
    onFollowVoiceSession: (sessionId) => {
      startNavigation(async () => {
        if (await switchSession(sessionId)) {
          setArchive(null)
        }
      })
    },
    onActiveSessionUpdated: () => {
      void refreshSession()
    },
  })

  const groupedSessions = useMemo(() => groupSessions(sessions), [sessions])

  const openSession = (session: SessionSummary) => {
    if (editingId === session.id) return
    if (session.archived) {
      setArchive(session)
      onNavigate()
      return
    }
    startNavigation(async () => {
      if (await switchSession(session.id)) {
        setArchive(null)
        onNavigate()
      }
    })
  }

  const startRename = (session: SessionSummary, displayTitle: string) => {
    setEditingId(session.id)
    setEditingTitle(session.custom_title || displayTitle)
  }

  const cancelRename = () => {
    setEditingId(null)
    setEditingTitle("")
  }

  const commitRename = async (sessionId: string) => {
    const nextTitle = editingTitle.trim()
    setEditingId(null)
    try {
      await updateSession(sessionId, { title: nextTitle })
      await queryClient.invalidateQueries({ queryKey: sessionHistoryQueryKey })
    } catch (error) {
      console.error("Failed to rename session:", error)
      toast.error(t("chat.sessionRenameFailed"))
    }
  }

  const togglePin = (session: SessionSummary) => {
    startNavigation(async () => {
      try {
        await updateSession(session.id, { pinned: !session.pinned })
        await queryClient.invalidateQueries({
          queryKey: sessionHistoryQueryKey,
        })
      } catch (error) {
        console.error("Failed to pin session:", error)
        toast.error(t("chat.sessionPinFailed"))
      }
    })
  }

  const deleteChat = (id: string) => {
    startNavigation(async () => {
      try {
        await deleteSession(id)
        if (id === activeSessionId) {
          await newChat()
        }
        await queryClient.invalidateQueries({
          queryKey: sessionHistoryQueryKey,
        })
      } catch (error) {
        console.error("Failed to delete session:", error)
        toast.error(t("chat.sessionDeleteFailed"))
      }
    })
  }

  const filterTabs: Array<{ key: SessionSourceFilter; label: string }> = [
    { key: "all", label: t("chat.filterAll") },
    { key: "voice", label: t("chat.filterVoice") },
    { key: "web", label: t("chat.filterWeb") },
  ]

  return (
    <nav
      aria-label={t("chat.sessions")}
      className="flex min-h-0 flex-1 flex-col"
    >
      <div className="shrink-0 space-y-2 p-3 pb-2">
        <div className="flex items-center gap-1.5">
          <Button
            variant="outline"
            size="sm"
            className="min-w-0 flex-1 justify-start gap-2"
            disabled={isNavigating}
            onClick={() => {
              setArchive(null)
              void newChat()
              onNavigate()
            }}
          >
            <IconPlus className="size-4 shrink-0" />
            <span className="truncate">{t("chat.newChat")}</span>
          </Button>
          <Button
            type="button"
            variant={followVoice ? "secondary" : "ghost"}
            size="sm"
            title={t("chat.followVoiceHint")}
            aria-pressed={followVoice}
            className="shrink-0 gap-1.5 px-2.5 text-xs"
            onClick={() => setFollowVoice((prev) => !prev)}
          >
            <span
              className={`size-1.5 rounded-full ${
                followVoice ? "bg-emerald-500 animate-pulse" : "bg-muted-foreground/40"
              }`}
            />
            <IconMicrophone className="size-3.5" />
            <span className="hidden sm:inline">{t("chat.followVoice")}</span>
          </Button>
        </div>

        <div className="relative">
          <IconSearch className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <input
            type="text"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder={t("chat.searchSessionsPlaceholder")}
            className="border-input bg-background/60 placeholder:text-muted-foreground focus-visible:ring-ring h-8 w-full rounded-md border pr-7 pl-8 text-xs outline-none focus-visible:ring-1"
          />
          {searchQuery && (
            <button
              type="button"
              aria-label={t("chat.clearSearch")}
              className="text-muted-foreground hover:text-foreground absolute top-1/2 right-2 -translate-y-1/2"
              onClick={() => setSearchQuery("")}
            >
              <IconX className="size-3.5" />
            </button>
          )}
        </div>

        <div className="bg-muted/50 grid grid-cols-3 gap-0.5 rounded-md p-0.5">
          {filterTabs.map((tab) => {
            const active = sourceFilter === tab.key
            return (
              <button
                key={tab.key}
                type="button"
                className={`rounded-sm px-2 py-1 text-[11px] font-medium transition-colors ${
                  active
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
                onClick={() => setSourceFilter(tab.key)}
              >
                {tab.label}
              </button>
            )
          })}
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {groupedSessions.map((group) => (
          <div key={group.key} className="mb-2">
            <h2 className="text-muted-foreground px-2 pt-2 pb-1 text-[11px] font-medium">
              {t(`chat.sessionGroups.${group.key}`)}
            </h2>
            <SidebarMenu className="gap-0.5">
              {group.items.map((session) => {
                const displayTitle =
                  session.archived && !session.custom_title
                    ? t("chat.voiceArchiveTitle", { date: session.title })
                    : session.title.trim().split(/\r?\n/, 1)[0]
                const isActive =
                  session.id === (archive?.id ?? activeSessionId)
                const isLive = Boolean(
                  session.active || (isActive && isTyping),
                )
                const isVoice =
                  session.source === "voice" || Boolean(session.archived)
                const updated = dayjs(session.updated)
                const isEditing = editingId === session.id

                return (
                  <SidebarMenuItem key={session.id}>
                    {isEditing ? (
                      <form
                        className="flex h-9 items-center gap-1 px-1.5"
                        onSubmit={(e) => {
                          e.preventDefault()
                          void commitRename(session.id)
                        }}
                      >
                        <input
                          ref={renameInputRef}
                          type="text"
                          value={editingTitle}
                          onChange={(e) => setEditingTitle(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === "Escape") {
                              e.preventDefault()
                              cancelRename()
                            }
                          }}
                          className="border-input bg-background focus-visible:ring-ring h-7 min-w-0 flex-1 rounded border px-2 text-xs outline-none focus-visible:ring-1"
                        />
                        <button
                          type="submit"
                          aria-label={t("chat.saveRename")}
                          className="text-muted-foreground hover:text-foreground p-1"
                        >
                          <IconCheck className="size-3.5" />
                        </button>
                        <button
                          type="button"
                          aria-label={t("chat.cancelRename")}
                          className="text-muted-foreground hover:text-foreground p-1"
                          onClick={cancelRename}
                        >
                          <IconX className="size-3.5" />
                        </button>
                      </form>
                    ) : (
                      <>
                        <SidebarMenuButton
                          type="button"
                          title={displayTitle}
                          aria-current={isActive ? "true" : undefined}
                          isActive={isActive}
                          disabled={isNavigating}
                          className="h-9 cursor-pointer gap-1.5 px-2.5"
                          onClick={() => openSession(session)}
                          onDoubleClick={() =>
                            startRename(session, displayTitle)
                          }
                        >
                          <span className="relative flex shrink-0 items-center">
                            {isVoice ? (
                              <IconMicrophone
                                className="text-muted-foreground size-3.5"
                                aria-hidden
                              />
                            ) : (
                              <IconMessage
                                className="text-muted-foreground/70 size-3.5"
                                aria-hidden
                              />
                            )}
                            {isLive && (
                              <span
                                className="absolute -top-0.5 -right-0.5 size-1.5 rounded-full bg-emerald-500 animate-pulse"
                                aria-label={t("chat.sessionLive")}
                              />
                            )}
                          </span>
                          <span className="min-w-0 flex-1 truncate">
                            {displayTitle}
                          </span>
                          {updated.isValid() && (
                            <time
                              dateTime={session.updated}
                              className="text-muted-foreground/80 shrink-0 text-[11px] tabular-nums"
                            >
                              {updated.isSame(dayjs(), "day")
                                ? updated.format("HH:mm")
                                : updated.format("M/D")}
                            </time>
                          )}
                        </SidebarMenuButton>
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <SidebarMenuAction
                              showOnHover
                              className="top-2! right-1.5 cursor-pointer"
                              aria-label={t("chat.sessionActions", {
                                title: displayTitle,
                              })}
                              disabled={isNavigating}
                            >
                              <IconDots className="size-4" />
                            </SidebarMenuAction>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="start">
                            <DropdownMenuItem
                              onSelect={() =>
                                startRename(session, displayTitle)
                              }
                            >
                              <IconPencil className="size-4" />
                              {t("chat.renameSession")}
                            </DropdownMenuItem>
                            <DropdownMenuItem
                              onSelect={() => togglePin(session)}
                            >
                              {session.pinned ? (
                                <IconPinnedOff className="size-4" />
                              ) : (
                                <IconPin className="size-4" />
                              )}
                              {session.pinned
                                ? t("chat.unpinSession")
                                : t("chat.pinSession")}
                            </DropdownMenuItem>
                            {!session.archived && (
                              <DropdownMenuItem
                                variant="destructive"
                                onSelect={() => deleteChat(session.id)}
                              >
                                <IconTrash className="size-4" />
                                {t("chat.deleteSession")}
                              </DropdownMenuItem>
                            )}
                          </DropdownMenuContent>
                        </DropdownMenu>
                      </>
                    )}
                  </SidebarMenuItem>
                )
              })}
            </SidebarMenu>
          </div>
        ))}

        {history.isPending && (
          <p
            role="status"
            className="text-muted-foreground px-2.5 py-2 text-xs"
          >
            {t("labels.loading")}
          </p>
        )}
        {history.isError && (
          <div className="px-2.5 py-2 text-xs">
            <p role="alert" className="text-destructive">
              {t("chat.historyLoadFailed")}
            </p>
            <Button
              variant="ghost"
              size="sm"
              className="mt-1"
              onClick={() =>
                void (history.isFetchNextPageError
                  ? history.fetchNextPage()
                  : history.refetch())
              }
            >
              {t("chat.retry")}
            </Button>
          </div>
        )}
        {history.isSuccess && sessions.length === 0 && (
          <p className="text-muted-foreground px-2.5 py-2 text-xs">
            {searchQuery || sourceFilter !== "all"
              ? t("chat.noMatchingSessions")
              : t("chat.noHistory")}
          </p>
        )}
        {!history.isError && history.hasNextPage && (
          <Button
            variant="ghost"
            size="sm"
            className="text-muted-foreground mt-1 w-full justify-start"
            disabled={history.isFetching}
            onClick={() => void history.fetchNextPage()}
          >
            {t(history.isFetchingNextPage ? "labels.loading" : "chat.loadMore")}
          </Button>
        )}
      </div>
    </nav>
  )
}
