import { launcherFetch } from "@/api/http"

export type SessionSource = "voice" | "web"
export type SessionSourceFilter = "all" | SessionSource

export interface SessionSummary {
  id: string
  title: string
  custom_title?: string
  preview: string
  message_count: number
  created: string
  updated: string
  archived?: boolean
  pinned?: boolean
  source?: SessionSource
  active?: boolean
}

export interface SessionEventPayload {
  latest_session_id?: string
  latest_voice_session_id?: string
  latest_voice_updated?: string
  active_session_ids?: string[]
  timestamp: number
}

export interface SessionDetail {
  id: string
  messages: {
    role: "user" | "assistant"
    content: string
    message_id?: string
    reaction?: string
    reply_to?: string
    created_at?: string
    kind?: "normal" | "thought" | "tool_calls"
    model_name?: string
    media?: string[]
    attachments?: {
      type?: "image" | "audio" | "video" | "file"
      url: string
      filename?: string
      content_type?: string
    }[]
    tool_calls?: {
      id?: string
      type?: string
      function?: {
        name?: string
        arguments?: string
      }
      extra_content?: {
        tool_feedback_explanation?: string
      }
    }[]
  }[]
  summary: string
  created: string
  updated: string
}

export async function getSessions(
  offset: number = 0,
  limit: number = 50,
  opts?: { q?: string; source?: SessionSourceFilter },
): Promise<SessionSummary[]> {
  const params = new URLSearchParams({
    offset: offset.toString(),
    limit: limit.toString(),
  })
  if (opts?.q?.trim()) {
    params.set("q", opts.q.trim())
  }
  if (opts?.source && opts.source !== "all") {
    params.set("source", opts.source)
  }

  const res = await launcherFetch(`/api/sessions?${params.toString()}`)
  if (!res.ok) {
    throw new Error(`Failed to fetch sessions: ${res.status}`)
  }
  return res.json()
}

export async function updateSession(
  id: string,
  patch: { title?: string; pinned?: boolean },
): Promise<SessionSummary> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  })
  if (!res.ok) {
    throw new Error(`Failed to update session ${id}: ${res.status}`)
  }
  return res.json()
}

export async function getSessionHistory(id: string): Promise<SessionDetail> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`)
  if (!res.ok) {
    throw new Error(`Failed to fetch session ${id}: ${res.status}`)
  }
  return res.json()
}

export async function deleteSession(id: string): Promise<void> {
  const res = await launcherFetch(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "DELETE",
  })
  if (!res.ok) {
    throw new Error(`Failed to delete session ${id}: ${res.status}`)
  }
}
