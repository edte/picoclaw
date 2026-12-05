import { IconAdjustmentsHorizontal } from "@tabler/icons-react"
import { useAtom, useAtomValue } from "jotai"
import {
  type ChangeEvent,
  type ClipboardEvent,
  type DragEvent,
  useEffect,
  useRef,
  useState,
} from "react"
import { useTranslation } from "react-i18next"

import { ArchivedVoiceThread } from "@/components/chat/archived-voice-thread"
import { AssistantMessage } from "@/components/chat/assistant-message"
import {
  ChatComposer,
  type ChatInputDisabledReason,
} from "@/components/chat/chat-composer"
import { ChatEmptyState } from "@/components/chat/chat-empty-state"
import { ModelSelector } from "@/components/chat/model-selector"
import { TypingIndicator } from "@/components/chat/typing-indicator"
import { UserMessage } from "@/components/chat/user-message"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  type DraftAttachment,
  buildChatAttachments,
  getTransferredFiles,
  hasFileTransfer,
} from "@/features/chat/attachment-input"
import { useChatModels } from "@/hooks/use-chat-models"
import { useGateway } from "@/hooks/use-gateway"
import { usePicoChat } from "@/hooks/use-pico-chat"
import type { AssistantDetailVisibility } from "@/store/chat"
import type { ConnectionState } from "@/store/chat"
import {
  activeVoiceArchiveAtom,
  assistantDetailVisibilityAtom,
  shouldShowAssistantMessage,
} from "@/store/chat"
import type { GatewayState } from "@/store/gateway"

function resolveChatInputDisabledReason({
  hasDefaultModel,
  connectionState,
  gatewayState,
}: {
  hasDefaultModel: boolean
  connectionState: ConnectionState
  gatewayState: GatewayState
}): ChatInputDisabledReason | null {
  if (gatewayState === "unknown") {
    return "gatewayUnknown"
  }

  if (gatewayState === "starting") {
    return "gatewayStarting"
  }

  if (gatewayState === "restarting") {
    return "gatewayRestarting"
  }

  if (gatewayState === "stopping") {
    return "gatewayStopping"
  }

  if (gatewayState === "stopped") {
    return "gatewayStopped"
  }

  if (gatewayState === "error") {
    return "gatewayError"
  }

  if (connectionState === "connecting") {
    return "websocketConnecting"
  }

  if (connectionState === "error") {
    return "websocketError"
  }

  if (connectionState === "disconnected") {
    return "websocketDisconnected"
  }

  if (!hasDefaultModel) {
    return "noDefaultModel"
  }

  return null
}

export function ChatPage() {
  const { t } = useTranslation()
  const scrollRef = useRef<HTMLDivElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const dragDepthRef = useRef(0)
  const displayedSessionRef = useRef<string | null>(null)
  const [isAtBottom, setIsAtBottom] = useState(true)
  const [hasScrolled, setHasScrolled] = useState(false)
  const [input, setInput] = useState("")
  const [attachments, setAttachments] = useState<DraftAttachment[]>([])
  const [isSending, setIsSending] = useState(false)
  const attachmentPreviews = useRef(new Set<string>())
  const [isDragActive, setIsDragActive] = useState(false)
  const archive = useAtomValue(activeVoiceArchiveAtom)
  const [assistantDetailVisibility, setAssistantDetailVisibility] = useAtom(
    assistantDetailVisibilityAtom,
  )

  const assistantDetailVisibilityOptions: Array<{
    value: AssistantDetailVisibility
    label: string
  }> = [
    { value: "none", label: t("chat.assistantDetailVisibility.none") },
    { value: "thought", label: t("chat.assistantDetailVisibility.thought") },
    {
      value: "tool_calls",
      label: t("chat.assistantDetailVisibility.toolCalls"),
    },
    { value: "all", label: t("chat.assistantDetailVisibility.all") },
  ]

  const {
    messages,
    connectionState,
    isTyping,
    activeSessionId,
    contextUsage,
    sendMessage,
  } = usePicoChat()

  const { state: gwState } = useGateway()
  const isGatewayRunning = gwState === "running"

  const {
    defaultModelName,
    hasAvailableModels,
    apiKeyModels,
    oauthModels,
    localModels,
    handleSetDefault,
  } = useChatModels({ isConnected: isGatewayRunning })
  const hasDefaultModel = Boolean(defaultModelName)
  const inputDisabledReason = resolveChatInputDisabledReason({
    hasDefaultModel,
    connectionState,
    gatewayState: gwState,
  })
  const canInput = inputDisabledReason === null

  const syncScrollState = (element: HTMLDivElement) => {
    const { clientHeight, scrollHeight, scrollTop } = element
    setHasScrolled(scrollTop > 0)
    setIsAtBottom(scrollHeight - scrollTop <= clientHeight + 10)
  }

  const handleScroll = (e: React.UIEvent<HTMLDivElement>) => {
    syncScrollState(e.currentTarget)
  }

  useEffect(() => {
    if (scrollRef.current) {
      if (isAtBottom || displayedSessionRef.current !== activeSessionId) {
        scrollRef.current.scrollTop = scrollRef.current.scrollHeight
      }
      syncScrollState(scrollRef.current)
      displayedSessionRef.current = activeSessionId
    } else {
      displayedSessionRef.current = null
    }
  }, [activeSessionId, archive, messages, isTyping, isAtBottom])

  useEffect(() => {
    const previews = attachmentPreviews.current
    return () => previews.forEach((url) => URL.revokeObjectURL(url))
  }, [])

  const releasePreview = ({ previewUrl }: DraftAttachment) => {
    if (previewUrl) {
      URL.revokeObjectURL(previewUrl)
      attachmentPreviews.current.delete(previewUrl)
    }
  }

  const handleSend = async () => {
    if ((!input.trim() && attachments.length === 0) || !canInput || isSending)
      return
    setIsSending(true)
    try {
      if (
        await sendMessage({
          content: input,
          attachments: attachments.map(({ file }) => file),
        })
      ) {
        setInput((current) => (current === input ? "" : current))
        attachments.forEach(releasePreview)
        setAttachments([])
      }
    } finally {
      setIsSending(false)
    }
  }

  const handleAddAttachments = () => {
    if (!canInput || isSending) return
    fileInputRef.current?.click()
  }

  const handleRemoveAttachment = (index: number) => {
    const attachment = attachments[index]
    if (isSending || !attachment) return
    releasePreview(attachment)
    setAttachments((prev) => prev.filter((_, itemIndex) => itemIndex !== index))
  }

  const appendFiles = (files: readonly File[]) => {
    if (!canInput || isSending || files.length === 0) {
      return
    }

    const nextAttachments = buildChatAttachments(files, attachments.length, t)
    if (nextAttachments.length === 0) {
      return
    }

    for (const { previewUrl } of nextAttachments) {
      if (previewUrl) attachmentPreviews.current.add(previewUrl)
    }
    setAttachments((prev) => [...prev, ...nextAttachments])
  }

  const handleFileSelection = (event: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.target.files ?? [])
    event.target.value = ""

    if (files.length === 0) {
      return
    }

    appendFiles(files)
  }

  const resetDragState = () => {
    dragDepthRef.current = 0
    setIsDragActive(false)
  }

  const handleComposerPaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    const files = getTransferredFiles(event.clipboardData)
    if (files.length === 0) {
      return
    }

    appendFiles(files)
  }

  const handleComposerDragEnter = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    if (!canInput) {
      return
    }
    dragDepthRef.current += 1
    setIsDragActive(true)
  }

  const handleComposerDragLeave = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    if (!canInput) {
      resetDragState()
      return
    }
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
    if (dragDepthRef.current === 0) {
      setIsDragActive(false)
    }
  }

  const handleComposerDragOver = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    event.dataTransfer.dropEffect = canInput ? "copy" : "none"
  }

  const handleComposerDrop = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    const files = getTransferredFiles(event.dataTransfer)
    resetDragState()

    if (!canInput || files.length === 0) {
      return
    }

    appendFiles(files)
  }

  const canSubmit =
    canInput && (Boolean(input.trim()) || attachments.length > 0)

  const chatTitle = messages
    .find((message) => message.role === "user" && message.content.trim())
    ?.content.trim()
    .split(/\r?\n/, 1)[0]
  const headerClass = "border-border/60 border-b px-4 pt-0 md:px-6"

  if (archive) {
    return (
      <div className="bg-background flex h-full flex-col">
        <PageHeader
          title={t("chat.voiceArchiveTitle", { date: archive.title })}
          className={headerClass}
        >
          <span className="text-muted-foreground text-xs">
            {t("chat.voiceArchiveDescription")}
          </span>
        </PageHeader>
        <ArchivedVoiceThread key={archive.id} session={archive} />
      </div>
    )
  }

  return (
    <div className="bg-background flex h-full flex-col">
      <PageHeader
        title={chatTitle || t("chat.newChat")}
        className={headerClass + (hasScrolled ? " shadow-xs" : "")}
      >
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              aria-label={t("chat.showAssistantDetails")}
              title={t("chat.showAssistantDetails")}
            >
              <IconAdjustmentsHorizontal />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-36">
            <DropdownMenuRadioGroup
              value={assistantDetailVisibility}
              onValueChange={(value) =>
                setAssistantDetailVisibility(value as AssistantDetailVisibility)
              }
            >
              {assistantDetailVisibilityOptions.map((option) => (
                <DropdownMenuRadioItem key={option.value} value={option.value}>
                  {option.label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </PageHeader>

      <div
        ref={scrollRef}
        onScroll={handleScroll}
        data-slot="chat-transcript"
        className="min-h-0 flex-1 overflow-y-auto px-4 py-5 md:px-8"
      >
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 pb-3">
          {messages.length === 0 && !isTyping && (
            <ChatEmptyState
              hasAvailableModels={hasAvailableModels}
              defaultModelName={defaultModelName}
              isConnected={isGatewayRunning}
            />
          )}

          {messages.map((msg) => {
            if (
              !shouldShowAssistantMessage(assistantDetailVisibility, msg.kind)
            ) {
              return null
            }

            const quote = msg.replyTo
              ? messages.find((candidate) => candidate.id === msg.replyTo)
                  ?.content
              : undefined
            return (
              <div key={msg.id} className="flex w-full flex-col">
                {quote && (
                  <blockquote className="text-muted-foreground max-w-full truncate border-l-2 pl-2 text-sm">
                    {quote}
                  </blockquote>
                )}
                {msg.role === "assistant" ? (
                  <AssistantMessage
                    content={msg.content}
                    attachments={msg.attachments}
                    kind={msg.kind}
                    modelName={msg.modelName}
                    toolCalls={msg.toolCalls}
                    timestamp={msg.timestamp}
                  />
                ) : (
                  <UserMessage
                    content={msg.content}
                    attachments={msg.attachments}
                    timestamp={msg.timestamp}
                  />
                )}
                {msg.reaction && (
                  <span
                    className={`bg-muted w-fit rounded-full px-2 py-0.5 text-sm ${
                      msg.role === "user" ? "self-end" : "self-start"
                    }`}
                  >
                    {msg.reaction}
                  </span>
                )}
              </div>
            )
          })}

          {isTyping && <TypingIndicator />}
        </div>
      </div>

      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="hidden"
        onChange={handleFileSelection}
      />

      <ChatComposer
        input={input}
        attachments={attachments}
        onInputChange={setInput}
        onAddAttachments={handleAddAttachments}
        onPaste={handleComposerPaste}
        onDragEnter={handleComposerDragEnter}
        onDragLeave={handleComposerDragLeave}
        onDragOver={handleComposerDragOver}
        onDrop={handleComposerDrop}
        onRemoveAttachment={handleRemoveAttachment}
        onSend={handleSend}
        onContextDetail={async () => {
          if (await sendMessage({ content: "/context" })) {
            setInput("")
          }
        }}
        inputDisabledReason={inputDisabledReason}
        canSend={canSubmit && !isSending}
        isSending={isSending}
        isDragActive={isDragActive}
        contextUsage={contextUsage}
        modelControl={
          hasAvailableModels && (
            <ModelSelector
              defaultModelName={defaultModelName}
              apiKeyModels={apiKeyModels}
              oauthModels={oauthModels}
              localModels={localModels}
              onValueChange={handleSetDefault}
            />
          )
        }
      />
    </div>
  )
}
