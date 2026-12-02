import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"

import { type SessionSummary, getSessionHistory } from "@/api/sessions"
import { UserMessage } from "@/components/chat/user-message"
import { formatMessageTime } from "@/hooks/use-pico-chat"

export function ArchivedVoiceThread({ session }: { session: SessionSummary }) {
  const { t } = useTranslation()
  const transcript = useQuery({
    queryKey: ["voice-history-session", session.id],
    queryFn: () => getSessionHistory(session.id),
  })

  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-4 py-6 md:px-8">
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 pb-4">
        {transcript.isLoading && <p role="status">{t("labels.loading")}</p>}
        {transcript.isError && (
          <p role="alert">{t("chat.historyLoadFailed")}</p>
        )}
        {transcript.data?.messages.length === 0 && <p>{t("chat.noHistory")}</p>}
        {transcript.data?.messages.map((message, index) =>
          message.role === "user" ? (
            <UserMessage
              key={index}
              content={message.content}
              timestamp={message.created_at}
            />
          ) : (
            <div key={index} className="flex flex-col gap-1">
              <span className="text-muted-foreground text-xs">
                {t("chat.voiceArchiveAssistant")}
                {message.created_at &&
                  ` · ${formatMessageTime(message.created_at)}`}
              </span>
              <p className="text-[15px] leading-relaxed wrap-break-word whitespace-pre-wrap">
                {message.content}
              </p>
            </div>
          ),
        )}
      </div>
    </div>
  )
}
