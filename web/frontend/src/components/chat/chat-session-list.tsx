import {
  IconDots,
  IconMicrophone,
  IconPlus,
  IconTrash,
} from "@tabler/icons-react"
import { useQueryClient } from "@tanstack/react-query"
import dayjs from "dayjs"
import { useAtom } from "jotai"
import { useEffect, useRef, useTransition } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { type SessionSummary, deleteSession } from "@/api/sessions"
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
  useSessionHistory,
} from "@/hooks/use-session-history"
import { activeVoiceArchiveAtom } from "@/store/chat"

export function ChatSessionList({ onNavigate }: { onNavigate: () => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { history, sessions } = useSessionHistory()
  const { activeSessionId, isTyping, newChat, switchSession } = usePicoChat()
  const [archive, setArchive] = useAtom(activeVoiceArchiveAtom)
  const [isNavigating, startNavigation] = useTransition()
  const wasTyping = useRef(false)

  useEffect(() => {
    if (wasTyping.current && !isTyping) {
      void queryClient.invalidateQueries({ queryKey: sessionHistoryQueryKey })
    }
    wasTyping.current = isTyping
  }, [isTyping, queryClient])

  const openSession = (session: SessionSummary) => {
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

  return (
    <nav
      aria-label={t("chat.sessions")}
      className="flex min-h-0 flex-1 flex-col"
    >
      <div className="shrink-0 p-3">
        <Button
          variant="outline"
          size="sm"
          className="w-full justify-start gap-2"
          disabled={isNavigating}
          onClick={() => {
            setArchive(null)
            void newChat()
            onNavigate()
          }}
        >
          <IconPlus className="size-4" />
          {t("chat.newChat")}
        </Button>
      </div>
      <h2 className="text-muted-foreground px-4 pt-2 pb-1.5 text-xs font-medium">
        {t("chat.sessions")}
      </h2>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        <SidebarMenu className="gap-0.5">
          {sessions.map((session) => {
            const title = session.archived
              ? t("chat.voiceArchiveTitle", { date: session.title })
              : session.title.trim().split(/\r?\n/, 1)[0]
            const isActive = session.id === (archive?.id ?? activeSessionId)
            const updated = dayjs(session.updated)
            return (
              <SidebarMenuItem key={session.id}>
                <SidebarMenuButton
                  type="button"
                  title={title}
                  aria-current={isActive ? "true" : undefined}
                  isActive={isActive}
                  disabled={isNavigating}
                  className="h-9 cursor-pointer gap-1.5 px-2.5"
                  onClick={() => openSession(session)}
                >
                  {session.archived && <IconMicrophone aria-hidden />}
                  <span className="min-w-0 flex-1 truncate">{title}</span>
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
                {!session.archived && (
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <SidebarMenuAction
                        showOnHover
                        className="top-2! right-1.5 cursor-pointer"
                        aria-label={t("chat.sessionActions", { title })}
                        disabled={isNavigating}
                      >
                        <IconDots className="size-4" />
                      </SidebarMenuAction>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="start">
                      <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => deleteChat(session.id)}
                      >
                        <IconTrash className="size-4" />
                        {t("chat.deleteSession")}
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}
              </SidebarMenuItem>
            )
          })}
        </SidebarMenu>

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
            {t("chat.noHistory")}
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
