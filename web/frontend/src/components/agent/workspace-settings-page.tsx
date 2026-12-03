import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useBlocker } from "@tanstack/react-router"
import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { launcherFetch } from "@/api/http"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"
import { Textarea } from "@/components/ui/textarea"
import { cn } from "@/lib/utils"

const settingIds = ["soul", "agent", "user", "memory", "voice"] as const
type SettingId = (typeof settingIds)[number]

interface WorkspaceSetting {
  filename: string
  content: string
  revision: string
}

function settingQueryKey(id: SettingId) {
  return ["workspace-setting", id] as const
}

export function WorkspaceSettingsPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [selected, setSelected] = useState<SettingId>("soul")
  const [drafts, setDrafts] = useState<
    Partial<Record<SettingId, WorkspaceSetting>>
  >({})
  const hasUnsavedChanges = Object.keys(drafts).length > 0
  const draft = drafts[selected]

  useBlocker({
    shouldBlockFn: () =>
      hasUnsavedChanges && !window.confirm(t("workspaceSettings.discardDraft")),
    enableBeforeUnload: hasUnsavedChanges,
  })

  const fileQuery = useQuery({
    queryKey: settingQueryKey(selected),
    queryFn: async ({ signal }): Promise<WorkspaceSetting> => {
      const res = await launcherFetch(`/api/workspace/settings/${selected}`, {
        signal,
      })
      if (!res.ok) throw new Error(t("workspaceSettings.loadError"))
      return res.json()
    },
    refetchOnWindowFocus: false,
    retry: false,
  })
  const file = draft ?? fileQuery.data

  function clearDraft(id: SettingId) {
    setDrafts((previous) => {
      const next = { ...previous }
      delete next[id]
      return next
    })
  }

  const save = useMutation({
    mutationFn: async ({
      id,
      draft,
    }: {
      id: SettingId
      draft: WorkspaceSetting
    }): Promise<WorkspaceSetting> => {
      await queryClient.cancelQueries({ queryKey: settingQueryKey(id) })
      const res = await launcherFetch(`/api/workspace/settings/${id}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          content: draft.content,
          revision: draft.revision,
        }),
      })
      if (res.status === 409) throw new Error(t("workspaceSettings.conflict"))
      if (res.status === 413) throw new Error(t("workspaceSettings.tooLarge"))
      if (!res.ok) throw new Error(t("workspaceSettings.saveError"))
      return res.json()
    },
    onSuccess: (updated, { id }) => {
      queryClient.setQueryData(settingQueryKey(id), updated)
      clearDraft(id)
      toast.success(t("workspaceSettings.saved"))
    },
  })

  const reload = async () => {
    if (draft && !window.confirm(t("workspaceSettings.discardDraft"))) return
    const result = await fileQuery.refetch()
    if (result.isSuccess) {
      clearDraft(selected)
      save.reset()
    }
  }

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title={t("navigation.rules_and_memory")}
        className="border-border/60 border-b px-4 pt-0 md:px-6"
      />
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-6 md:px-8">
        <div className="mx-auto flex w-full max-w-4xl flex-col gap-4">
          <div
            role="group"
            aria-label={t("navigation.rules_and_memory")}
            className="bg-muted flex w-fit flex-wrap gap-1 rounded-lg p-1"
          >
            {settingIds.map((id) => (
              <Button
                key={id}
                type="button"
                variant="ghost"
                size="sm"
                className={cn(
                  "text-muted-foreground",
                  selected === id && "bg-background text-foreground shadow-xs",
                )}
                aria-pressed={selected === id}
                disabled={
                  save.isPending || (fileQuery.isRefetching && !!save.error)
                }
                onClick={() => {
                  setSelected(id)
                  save.reset()
                }}
              >
                {t(`workspaceSettings.files.${id}`)}
                {drafts[id] && (
                  <span aria-label={t("workspaceSettings.unsaved")}>●</span>
                )}
              </Button>
            ))}
          </div>
          {fileQuery.isLoading && <p role="status">{t("labels.loading")}</p>}
          {!file && fileQuery.isError && (
            <p role="alert" className="text-destructive text-sm">
              {fileQuery.error.message}
            </p>
          )}
          {file && (
            <div className="bg-card border-border/60 overflow-hidden rounded-xl border">
              <label
                htmlFor="workspace-setting-content"
                className="text-muted-foreground border-border/60 block border-b px-4 py-3 font-mono text-xs"
              >
                {file.filename}
              </label>
              <Textarea
                id="workspace-setting-content"
                className="min-h-80 resize-y rounded-none border-0 bg-transparent px-4 py-3 font-mono leading-relaxed focus-visible:ring-0 dark:bg-transparent"
                spellCheck={false}
                value={file.content}
                readOnly={save.isPending || fileQuery.isRefetching}
                onChange={(event) => {
                  const content = event.target.value
                  if (
                    content === fileQuery.data?.content &&
                    file.revision === fileQuery.data.revision
                  ) {
                    clearDraft(selected)
                  } else {
                    setDrafts((previous) => ({
                      ...previous,
                      [selected]: { ...file, content },
                    }))
                  }
                }}
              />
            </div>
          )}
        </div>
      </div>
      {(file || fileQuery.isError || save.error) && (
        <footer className="bg-background border-border/60 shrink-0 border-t px-4 py-3 md:px-8">
          <div className="mx-auto flex max-w-4xl flex-wrap items-center gap-x-4 gap-y-2">
            <div className="min-w-0 grow text-sm">
              {save.error && (
                <p role="alert" className="text-destructive wrap-break-word">
                  {save.error.message}
                </p>
              )}
              {!save.error && hasUnsavedChanges && (
                <p className="text-muted-foreground">
                  {t("workspaceSettings.unsaved")}
                </p>
              )}
            </div>
            <div className="ml-auto flex shrink-0 gap-2">
              {(fileQuery.isError || save.error) && (
                <Button
                  type="button"
                  variant="outline"
                  onClick={reload}
                  disabled={fileQuery.isFetching || save.isPending}
                >
                  {t("workspaceSettings.reload")}
                </Button>
              )}
              {file && (
                <Button
                  type="button"
                  disabled={!draft || save.isPending || fileQuery.isRefetching}
                  onClick={() => draft && save.mutate({ id: selected, draft })}
                >
                  {t(save.isPending ? "common.saving" : "common.save")}
                </Button>
              )}
            </div>
          </div>
        </footer>
      )}
    </div>
  )
}
