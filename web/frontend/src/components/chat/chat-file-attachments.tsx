import { IconDownload, IconFileText } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import { cn } from "@/lib/utils"
import type { ChatAttachment } from "@/store/chat"

export function ChatFileAttachments({
  attachments,
  alignEnd = false,
}: {
  attachments: ChatAttachment[]
  alignEnd?: boolean
}) {
  const { t } = useTranslation()
  const files = attachments.filter((attachment) => attachment.type !== "image")
  if (files.length === 0) return null

  return (
    <div
      className={cn(
        "mt-1 flex max-w-full flex-wrap gap-3",
        alignEnd && "justify-end",
      )}
    >
      {files.map((file, index) => {
        const name = file.filename || t("chat.downloadAttachment")
        return (
          <div
            key={`${file.url}-${index}`}
            className="flex max-w-full flex-col gap-1.5"
          >
            {file.type === "video" && (
              <video
                src={file.url}
                controls
                preload="metadata"
                aria-label={name}
                className="max-h-72 w-full max-w-[min(28rem,100vw)] rounded-lg bg-black"
              />
            )}
            {file.type === "audio" && (
              <audio
                src={file.url}
                controls
                preload="none"
                aria-label={name}
                className="max-w-full"
              />
            )}
            <a
              href={file.url}
              download={file.filename || true}
              className="border-border/60 bg-card flex max-w-sm min-w-[200px] items-center gap-3 rounded-xl border px-3 py-2 text-sm hover:border-violet-500/30"
              title={name}
            >
              <IconFileText className="size-5 shrink-0 text-violet-500" />
              <span className="min-w-0 flex-1 truncate">{name}</span>
              <IconDownload className="text-muted-foreground size-4 shrink-0" />
            </a>
          </div>
        )
      })}
    </div>
  )
}
