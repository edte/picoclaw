import { IconDeviceFloppy } from "@tabler/icons-react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useMemo, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { getAppConfig, patchAppConfig } from "@/api/channels"
import {
  CronSection,
  ExecSection,
  MCPSection,
} from "@/components/config/config-sections"
import {
  type CoreConfigForm,
  EMPTY_FORM,
  buildFormFromConfig,
} from "@/components/config/form-model"
import { Button } from "@/components/ui/button"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"
import { refreshGatewayState } from "@/store/gateway"

import {
  buildCommandConfigPatch,
  buildMCPConfigPatch,
} from "./tool-settings-patch"

export function ToolSettingsForm({
  section,
  active = true,
}: {
  section: "mcp" | "commands"
  active?: boolean
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<Partial<CoreConfigForm>>({})
  const { data, error } = useQuery({
    queryKey: ["config"],
    queryFn: getAppConfig,
    enabled: active,
  })
  const baseline = useMemo(
    () => (data ? buildFormFromConfig(data) : EMPTY_FORM),
    [data],
  )
  const form = { ...baseline, ...draft }
  const isDirty = JSON.stringify(form) !== JSON.stringify(baseline)

  const saveMutation = useMutation({
    mutationFn: () =>
      patchAppConfig({
        tools:
          section === "mcp"
            ? buildMCPConfigPatch(form, baseline)
            : buildCommandConfigPatch(form),
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["config"], exact: true })
      setDraft({})
      void queryClient.invalidateQueries({ queryKey: ["tools"], exact: true })
      const gateway = await refreshGatewayState({ force: true })
      showSaveSuccessOrRestartToast(
        t,
        t("pages.config.save_success"),
        t(section === "mcp" ? "navigation.mcp" : "pages.config.sections.exec"),
        gateway?.restartRequired === true,
      )
    },
    onError: (err) => {
      toast.error(
        err instanceof Error ? err.message : t("pages.config.save_error"),
      )
    },
  })

  const updateField = <K extends keyof CoreConfigForm>(
    key: K,
    value: CoreConfigForm[K],
  ) => {
    setDraft((current) => ({ ...current, [key]: value }))
  }

  if (!data) {
    return (
      <p
        role={error ? "alert" : "status"}
        className={
          error ? "text-destructive text-sm" : "text-muted-foreground text-sm"
        }
      >
        {t(error ? "pages.config.load_error" : "labels.loading")}
      </p>
    )
  }

  const saving = saveMutation.isPending

  return (
    <div className="space-y-4">
      <fieldset className="min-w-0 space-y-4" disabled={saving}>
        {section === "mcp" ? (
          <MCPSection form={form} onFieldChange={updateField} />
        ) : (
          <>
            <ExecSection form={form} onFieldChange={updateField} />
            <CronSection form={form} onFieldChange={updateField} />
          </>
        )}
      </fieldset>
      <div className="border-border/60 flex flex-wrap items-center gap-2 border-t pt-4">
        {isDirty && (
          <p role="status" className="text-muted-foreground text-sm">
            {t("pages.config.unsaved_changes")}
          </p>
        )}
        <div className="ml-auto flex shrink-0 gap-2">
          <Button
            variant="outline"
            onClick={() => setDraft({})}
            disabled={!isDirty || saving}
          >
            {t("pages.config.undo_changes")}
          </Button>
          <Button
            onClick={() => saveMutation.mutate()}
            disabled={!isDirty || saving}
          >
            <IconDeviceFloppy className="size-4" />
            {t(saving ? "common.saving" : "common.save")}
          </Button>
        </div>
      </div>
    </div>
  )
}
