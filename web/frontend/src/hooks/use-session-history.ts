import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query"
import { useEffect, useRef } from "react"

import {
  type SessionEventPayload,
  type SessionSourceFilter,
  getSessions,
} from "@/api/sessions"

const LIMIT = 50
export const sessionHistoryQueryKey = ["session-history"] as const

export function useSessionHistory(opts?: {
  query?: string
  source?: SessionSourceFilter
}) {
  const query = opts?.query?.trim() ?? ""
  const source = opts?.source ?? "all"

  const history = useInfiniteQuery({
    queryKey: [...sessionHistoryQueryKey, { query, source }],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      getSessions(pageParam, LIMIT, { q: query, source }),
    getNextPageParam: (lastPage, _pages, offset) =>
      lastPage.length === LIMIT ? offset + LIMIT : undefined,
    refetchInterval: 30_000,
  })

  const sessions = new Map(
    history.data?.pages.flatMap((page) =>
      page.map((session) => [session.id, session] as const),
    ),
  )

  return { history, sessions: Array.from(sessions.values()) }
}

export function useSessionEvents({
  followVoice,
  activeSessionId,
  onFollowVoiceSession,
  onActiveSessionUpdated,
}: {
  followVoice: boolean
  activeSessionId: string
  onFollowVoiceSession: (sessionId: string) => void
  onActiveSessionUpdated: () => void
}) {
  const queryClient = useQueryClient()
  const followVoiceRef = useRef(followVoice)
  const activeSessionIdRef = useRef(activeSessionId)
  const onFollowRef = useRef(onFollowVoiceSession)
  const onRefreshRef = useRef(onActiveSessionUpdated)
  const lastVoiceRef = useRef<{ id: string; updated: string } | null>(null)

  followVoiceRef.current = followVoice
  activeSessionIdRef.current = activeSessionId
  onFollowRef.current = onFollowVoiceSession
  onRefreshRef.current = onActiveSessionUpdated

  useEffect(() => {
    if (typeof EventSource === "undefined") {
      return
    }

    const source = new EventSource("/api/sessions/events")

    const parsePayload = (event: MessageEvent): SessionEventPayload | null => {
      try {
        return JSON.parse(event.data) as SessionEventPayload
      } catch {
        return null
      }
    }

    const handleSnapshot = (event: MessageEvent) => {
      const payload = parsePayload(event)
      if (!payload) return
      if (payload.latest_voice_session_id) {
        lastVoiceRef.current = {
          id: payload.latest_voice_session_id,
          updated: payload.latest_voice_updated ?? "",
        }
      }
    }

    const handleChanged = (event: MessageEvent) => {
      const payload = parsePayload(event)
      void queryClient.invalidateQueries({ queryKey: sessionHistoryQueryKey })
      if (!payload) return

      const voiceId = payload.latest_voice_session_id ?? ""
      const voiceUpdated = payload.latest_voice_updated ?? ""
      const prevVoice = lastVoiceRef.current
      const voiceChanged =
        Boolean(voiceId) &&
        (!prevVoice ||
          prevVoice.id !== voiceId ||
          prevVoice.updated !== voiceUpdated)

      if (voiceChanged) {
        lastVoiceRef.current = { id: voiceId, updated: voiceUpdated }
        if (followVoiceRef.current && voiceId !== activeSessionIdRef.current) {
          onFollowRef.current(voiceId)
          return
        }
      }

      if (
        payload.latest_session_id &&
        payload.latest_session_id === activeSessionIdRef.current
      ) {
        onRefreshRef.current()
      }
    }

    source.addEventListener("sessions_snapshot", handleSnapshot as EventListener)
    source.addEventListener("sessions_changed", handleChanged as EventListener)

    return () => {
      source.removeEventListener(
        "sessions_snapshot",
        handleSnapshot as EventListener,
      )
      source.removeEventListener(
        "sessions_changed",
        handleChanged as EventListener,
      )
      source.close()
    }
  }, [queryClient])
}
