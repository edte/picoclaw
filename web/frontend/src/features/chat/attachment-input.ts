import type { TFunction } from "i18next"
import { toast } from "sonner"

const maxAttachments = 4
const maxAttachmentBytes = 20 * 1024 * 1024

export interface DraftAttachment {
  file: File
  previewUrl?: string
}

export function hasFileTransfer(dataTransfer: DataTransfer | null) {
  return Boolean(
    dataTransfer &&
    (dataTransfer.files.length > 0 ||
      Array.from(dataTransfer.items).some((item) => item.kind === "file")),
  )
}

export function getTransferredFiles(dataTransfer: DataTransfer | null): File[] {
  if (!dataTransfer) return []
  if (dataTransfer.files.length > 0) return Array.from(dataTransfer.files)
  return Array.from(dataTransfer.items)
    .filter((item) => item.kind === "file")
    .map((item) => item.getAsFile())
    .filter((file) => file !== null)
}

export function buildChatAttachments(
  files: readonly File[],
  alreadySelected: number,
  t: TFunction,
): DraftAttachment[] {
  const attachments: DraftAttachment[] = []
  for (const file of files) {
    if (alreadySelected + attachments.length >= maxAttachments) {
      toast.error(t("chat.attachmentLimit", { count: maxAttachments }))
      break
    }
    if (!file.size || file.size > maxAttachmentBytes) {
      toast.error(t("chat.attachmentSize", { name: file.name }))
      continue
    }
    const canPreview =
      /^image\/(jpeg|png|gif|webp|bmp)$/.test(file.type) ||
      /\.(jpeg|jpg|png|gif|webp|bmp)$/i.test(file.name)
    attachments.push({
      file,
      previewUrl: canPreview ? URL.createObjectURL(file) : undefined,
    })
  }
  return attachments
}
