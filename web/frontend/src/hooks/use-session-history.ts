import { useInfiniteQuery } from "@tanstack/react-query"

import { getSessions } from "@/api/sessions"

const LIMIT = 20
export const sessionHistoryQueryKey = ["session-history"]

export function useSessionHistory() {
  const history = useInfiniteQuery({
    queryKey: sessionHistoryQueryKey,
    initialPageParam: 0,
    queryFn: ({ pageParam }) => getSessions(pageParam, LIMIT),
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
