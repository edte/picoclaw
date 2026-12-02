import { IconCode, IconDeviceFloppy, IconTag } from "@tabler/icons-react"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Tabs } from "radix-ui"
import { useEffect, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { patchAppConfig, resetAppConfig } from "@/api/channels"
import { launcherFetch } from "@/api/http"
import { postLauncherDashboardSetup } from "@/api/launcher-auth"
import {
  getAutoStartStatus,
  getLauncherConfig,
  getSystemVersionInfo,
  setAutoStartEnabled as updateAutoStartEnabled,
  setLauncherConfig as updateLauncherConfig,
} from "@/api/system"
import {
  AgentDefaultsSection,
  DevicesSection,
  EvolutionSection,
  LauncherSection,
  RuntimeSection,
} from "@/components/config/config-sections"
import {
  type CoreConfigForm,
  EMPTY_FORM,
  EMPTY_LAUNCHER_FORM,
  type LauncherForm,
  type TurnProfileForm,
  buildFormFromConfig,
  parseCIDRText,
  parseFloatField,
  parseIntField,
  parseMultilineList,
} from "@/components/config/form-model"
import { PageHeader } from "@/components/page-header"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"
import { refreshGatewayState } from "@/store/gateway"

const configTabs = ["device", "access", "conversation", "advanced"] as const
const tabContentClass =
  "min-h-0 flex-1 overflow-y-auto px-4 py-5 data-[state=inactive]:hidden md:px-8"

function buildTurnProfilePatch(
  profile: TurnProfileForm,
): Record<string, unknown> {
  const result: Record<string, unknown> = {
    enabled: profile.enabled,
    history: { mode: profile.historyMode },
    system_prompt: { mode: profile.systemPromptMode },
    skills: { mode: profile.skillsMode },
    tools: { mode: profile.toolsMode },
  }

  if (profile.skillsMode === "custom") {
    result.skills = {
      mode: "custom",
      allow: parseMultilineList(profile.skillsAllowText),
    }
  }
  if (profile.toolsMode === "custom") {
    result.tools = {
      mode: "custom",
      allow: parseMultilineList(profile.toolsAllowText),
    }
  }

  return result
}

export function ConfigPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [form, setForm] = useState<CoreConfigForm>(EMPTY_FORM)
  const [baseline, setBaseline] = useState<CoreConfigForm>(EMPTY_FORM)
  const [launcherForm, setLauncherForm] =
    useState<LauncherForm>(EMPTY_LAUNCHER_FORM)
  const [launcherBaseline, setLauncherBaseline] =
    useState<LauncherForm>(EMPTY_LAUNCHER_FORM)
  const [autoStartEnabled, setAutoStartEnabled] = useState(false)
  const [autoStartBaseline, setAutoStartBaseline] = useState(false)
  const [saving, setSaving] = useState(false)
  const [showFactoryResetDialog, setShowFactoryResetDialog] = useState(false)

  const { data, isLoading, error } = useQuery({
    queryKey: ["config"],
    queryFn: async () => {
      const controller = new AbortController()
      const timer = setTimeout(() => controller.abort(), 5000)
      try {
        const res = await launcherFetch("/api/config", {
          signal: controller.signal,
        })
        if (!res.ok) {
          throw new Error("Failed to load config")
        }
        return res.json()
      } finally {
        clearTimeout(timer)
      }
    },
  })

  const { data: launcherConfig, isLoading: isLauncherLoading } = useQuery({
    queryKey: ["system", "launcher-config"],
    queryFn: getLauncherConfig,
  })

  const { data: versionInfo } = useQuery({
    queryKey: ["system", "version"],
    queryFn: getSystemVersionInfo,
    staleTime: 5 * 60 * 1000,
  })

  const {
    data: autoStartStatus,
    isLoading: isAutoStartLoading,
    error: autoStartError,
  } = useQuery({
    queryKey: ["system", "autostart"],
    queryFn: getAutoStartStatus,
  })

  useEffect(() => {
    if (!data) return
    const parsed = buildFormFromConfig(data)
    setForm(parsed)
    setBaseline(parsed)
  }, [data])

  useEffect(() => {
    if (!launcherConfig) return
    const parsed: LauncherForm = {
      port: String(launcherConfig.port),
      publicAccess: launcherConfig.public,
      allowedCIDRsText: (launcherConfig.allowed_cidrs ?? []).join("\n"),
      allowLocalhostBypass: launcherConfig.allow_localhost_bypass ?? true,
      trustedProxyCIDRsText: (launcherConfig.trusted_proxy_cidrs ?? []).join(
        "\n",
      ),
      dashboardPassword: "",
      dashboardPasswordConfirm: "",
    }
    setLauncherForm(parsed)
    setLauncherBaseline(parsed)
  }, [launcherConfig])

  useEffect(() => {
    if (!autoStartStatus) return
    setAutoStartEnabled(autoStartStatus.enabled)
    setAutoStartBaseline(autoStartStatus.enabled)
  }, [autoStartStatus])

  const configDirty = JSON.stringify(form) !== JSON.stringify(baseline)
  const launcherSettingsDirty =
    launcherForm.port !== launcherBaseline.port ||
    launcherForm.publicAccess !== launcherBaseline.publicAccess ||
    launcherForm.allowedCIDRsText !== launcherBaseline.allowedCIDRsText ||
    launcherForm.allowLocalhostBypass !==
      launcherBaseline.allowLocalhostBypass ||
    launcherForm.trustedProxyCIDRsText !==
      launcherBaseline.trustedProxyCIDRsText
  const launcherPasswordDirty =
    launcherForm.dashboardPassword.trim() !== "" ||
    launcherForm.dashboardPasswordConfirm.trim() !== ""
  const launcherDirty = launcherSettingsDirty || launcherPasswordDirty
  const autoStartDirty = autoStartEnabled !== autoStartBaseline
  const isDirty = configDirty || launcherDirty || autoStartDirty

  const autoStartSupported = autoStartStatus?.supported !== false
  const autoStartHint = autoStartError
    ? t("pages.config.autostart_load_error")
    : !autoStartSupported
      ? t("pages.config.autostart_unsupported")
      : autoStartStatus?.mode === "boot"
        ? t("pages.config.autostart_boot_hint")
        : t("pages.config.autostart_hint")

  const updateField = <K extends keyof CoreConfigForm>(
    key: K,
    value: CoreConfigForm[K],
  ) => {
    setForm((prev) => ({ ...prev, [key]: value }))
  }

  const updateLauncherField = <K extends keyof LauncherForm>(
    key: K,
    value: LauncherForm[K],
  ) => {
    setLauncherForm((prev) => ({ ...prev, [key]: value }))
  }

  const handleTurnProfileFieldChange = <K extends keyof TurnProfileForm>(
    key: K,
    value: TurnProfileForm[K],
  ) => {
    updateField("turnProfile", { ...form.turnProfile, [key]: value })
  }

  const handleReset = () => {
    setForm(baseline)
    setLauncherForm(launcherBaseline)
    setAutoStartEnabled(autoStartBaseline)
    toast.info(t("pages.config.reset_success"))
  }

  const handleFactoryReset = async () => {
    try {
      await resetAppConfig()
      const fresh = await launcherFetch("/api/config").then((r) => r.json())
      const parsed = buildFormFromConfig(fresh)
      setForm(parsed)
      setBaseline(parsed)
      await queryClient.invalidateQueries({ queryKey: ["config"] })
      await refreshGatewayState()
      toast.success(t("pages.config.factory_reset_success"))
    } catch (err) {
      toast.error(
        err instanceof Error
          ? err.message
          : t("pages.config.factory_reset_error"),
      )
    } finally {
      setShowFactoryResetDialog(false)
    }
  }

  const handleSave = async () => {
    try {
      setSaving(true)
      const password = launcherForm.dashboardPassword.trim()
      const confirm = launcherForm.dashboardPasswordConfirm.trim()
      if (launcherPasswordDirty) {
        if (!password) {
          throw new Error(t("pages.config.dashboard_password_required"))
        }
        if (password !== confirm) {
          throw new Error(t("pages.config.dashboard_password_mismatch"))
        }
        if (Array.from(password).length < 8) {
          throw new Error(t("pages.config.dashboard_password_min_length"))
        }
      }

      if (configDirty) {
        const workspace = form.workspace.trim()
        const dmScope = form.dmScope.trim()

        if (!workspace) {
          throw new Error("Workspace path is required.")
        }
        if (!dmScope) {
          throw new Error("Session scope is required.")
        }

        const maxTokens = parseIntField(form.maxTokens, "Max tokens", {
          min: 1,
        })
        const contextWindow = form.contextWindow.trim()
          ? parseIntField(form.contextWindow, "Context window", { min: 1 })
          : undefined
        const maxToolIterations = parseIntField(
          form.maxToolIterations,
          "Max tool iterations",
          { min: 1 },
        )
        const toolFeedbackMaxArgsLength = parseIntField(
          form.toolFeedbackMaxArgsLength,
          "Tool feedback max args length",
          { min: 0 },
        )
        const summarizeMessageThreshold = parseIntField(
          form.summarizeMessageThreshold,
          "Summarize message threshold",
          { min: 1 },
        )
        const summarizeTokenPercent = parseIntField(
          form.summarizeTokenPercent,
          "Summarize token percent",
          { min: 1, max: 100 },
        )
        const turnProfile = buildTurnProfilePatch(form.turnProfile)
        const heartbeatInterval = parseIntField(
          form.heartbeatInterval,
          "Heartbeat interval",
          { min: 1 },
        )
        const evolutionMinTaskCount = parseIntField(
          form.evolutionMinTaskCount,
          "Evolution minimum task count",
          { min: 1 },
        )
        const evolutionMinSuccessRatio = parseFloatField(
          form.evolutionMinSuccessRatio,
          "Evolution minimum success ratio",
          { min: 0.01, max: 1 },
        )
        await patchAppConfig({
          agents: {
            defaults: {
              workspace,
              restrict_to_workspace: form.restrictToWorkspace,
              split_on_marker: form.splitOnMarker,
              tool_feedback: {
                enabled: form.toolFeedbackEnabled,
                max_args_length: toolFeedbackMaxArgsLength,
                separate_messages: form.toolFeedbackSeparateMessages,
              },
              max_tokens: maxTokens,
              context_window: contextWindow,
              max_tool_iterations: maxToolIterations,
              summarize_message_threshold: summarizeMessageThreshold,
              summarize_token_percent: summarizeTokenPercent,
              turn_profile: turnProfile,
            },
          },
          session: {
            dm_scope: dmScope,
          },
          evolution: {
            enabled: form.evolutionEnabled,
            mode: form.evolutionMode,
            state_dir:
              form.evolutionStateDir.trim() === ""
                ? null
                : form.evolutionStateDir.trim(),
            min_task_count: evolutionMinTaskCount,
            min_success_ratio: evolutionMinSuccessRatio,
            cold_path_trigger: form.evolutionColdPathTrigger,
            cold_path_times: parseMultilineList(
              form.evolutionColdPathTimesText,
            ),
          },
          heartbeat: {
            enabled: form.heartbeatEnabled,
            interval: heartbeatInterval,
          },
          devices: {
            enabled: form.devicesEnabled,
            monitor_usb: form.monitorUSB,
          },
        })

        setBaseline(form)
        queryClient.invalidateQueries({ queryKey: ["config"] })
      }

      let savedLauncherForm: LauncherForm | null = null
      if (launcherSettingsDirty) {
        const port = parseIntField(launcherForm.port, "Service port", {
          min: 1,
          max: 65535,
        })
        const allowedCIDRs = parseCIDRText(launcherForm.allowedCIDRsText)
        const trustedProxyCIDRs = parseCIDRText(
          launcherForm.trustedProxyCIDRsText,
        )
        const savedLauncherConfig = await updateLauncherConfig({
          port,
          public: launcherForm.publicAccess,
          allowed_cidrs: allowedCIDRs,
          allow_localhost_bypass: launcherForm.allowLocalhostBypass,
          trusted_proxy_cidrs: trustedProxyCIDRs,
        })
        const parsedLauncher: LauncherForm = {
          port: String(savedLauncherConfig.port),
          publicAccess: savedLauncherConfig.public,
          allowedCIDRsText: (savedLauncherConfig.allowed_cidrs ?? []).join(
            "\n",
          ),
          allowLocalhostBypass:
            savedLauncherConfig.allow_localhost_bypass ?? true,
          trustedProxyCIDRsText: (
            savedLauncherConfig.trusted_proxy_cidrs ?? []
          ).join("\n"),
          dashboardPassword: "",
          dashboardPasswordConfirm: "",
        }
        savedLauncherForm = parsedLauncher
        setLauncherForm(parsedLauncher)
        setLauncherBaseline(parsedLauncher)
        queryClient.setQueryData(
          ["system", "launcher-config"],
          savedLauncherConfig,
        )
      }

      if (launcherPasswordDirty) {
        const result = await postLauncherDashboardSetup(password, confirm)
        if (!result.ok) {
          throw new Error(result.error)
        }

        const clearedLauncherForm = savedLauncherForm ?? {
          ...launcherForm,
          dashboardPassword: "",
          dashboardPasswordConfirm: "",
        }
        setLauncherForm(clearedLauncherForm)
        if (savedLauncherForm) {
          setLauncherBaseline(savedLauncherForm)
        }
      }

      if (autoStartDirty) {
        if (!autoStartSupported) {
          throw new Error(t("pages.config.autostart_unsupported"))
        }
        const status = await updateAutoStartEnabled(autoStartEnabled)
        setAutoStartEnabled(status.enabled)
        setAutoStartBaseline(status.enabled)
        queryClient.setQueryData(["system", "autostart"], status)
      }

      const gateway =
        configDirty || launcherDirty
          ? await refreshGatewayState({ force: true })
          : undefined
      showSaveSuccessOrRestartToast(
        t,
        t("pages.config.save_success"),
        t("navigation.config"),
        gateway?.restartRequired === true,
      )
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : t("pages.config.save_error"),
      )
    } finally {
      setSaving(false)
    }
  }

  const factoryResetButton = (
    <AlertDialog
      open={showFactoryResetDialog}
      onOpenChange={setShowFactoryResetDialog}
    >
      <AlertDialogTrigger asChild>
        <Button variant="destructive" disabled={saving}>
          {t("pages.config.factory_reset")}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t("pages.config.factory_reset_confirm_title")}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t("pages.config.factory_reset_confirm_desc")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={handleFactoryReset}>
            {t("pages.config.factory_reset_confirm")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title={t("navigation.config")}
        className="border-border/60 border-b px-4 pt-0 md:px-6"
      />
      {isLoading ? (
        <p
          role="status"
          className="text-muted-foreground px-4 py-6 text-sm md:px-8"
        >
          {t("labels.loading")}
        </p>
      ) : error ? (
        <div className="space-y-4 px-4 py-6 md:px-8">
          <p role="alert" className="text-destructive text-sm">
            {t("pages.config.load_error")}
          </p>
          {factoryResetButton}
        </div>
      ) : (
        <>
          <Tabs.Root
            defaultValue="device"
            className="flex min-h-0 flex-1 flex-col"
          >
            <div className="border-border/60 shrink-0 border-b px-4 py-3 md:px-8">
              <div className="mx-auto w-full max-w-4xl">
                <Tabs.List
                  aria-label={t("navigation.config")}
                  className="bg-muted flex w-fit flex-wrap gap-1 rounded-lg p-1"
                >
                  {configTabs.map((tab) => (
                    <Tabs.Trigger
                      key={tab}
                      value={tab}
                      className="text-muted-foreground hover:text-foreground focus-visible:ring-ring data-[state=active]:bg-background data-[state=active]:text-foreground rounded-md px-3 py-1.5 text-sm font-medium focus-visible:ring-2 focus-visible:outline-none data-[state=active]:shadow-xs"
                    >
                      {t("pages.config.tabs." + tab)}
                    </Tabs.Trigger>
                  ))}
                </Tabs.List>
              </div>
            </div>
            <Tabs.Content value="device" forceMount className={tabContentClass}>
              <div className="mx-auto w-full max-w-4xl">
                <DevicesSection
                  form={form}
                  onFieldChange={updateField}
                  autoStartEnabled={autoStartEnabled}
                  autoStartHint={autoStartHint}
                  autoStartDisabled={
                    isAutoStartLoading ||
                    Boolean(autoStartError) ||
                    !autoStartSupported ||
                    saving
                  }
                  onAutoStartChange={setAutoStartEnabled}
                />
              </div>
            </Tabs.Content>
            <Tabs.Content value="access" forceMount className={tabContentClass}>
              <div className="mx-auto w-full max-w-4xl">
                <LauncherSection
                  launcherForm={launcherForm}
                  onFieldChange={updateLauncherField}
                  disabled={saving || isLauncherLoading}
                />
              </div>
            </Tabs.Content>
            <Tabs.Content
              value="conversation"
              forceMount
              className={tabContentClass}
            >
              <div className="mx-auto w-full max-w-4xl space-y-4">
                <RuntimeSection form={form} onFieldChange={updateField} />
                <AgentDefaultsSection
                  form={form}
                  onFieldChange={updateField}
                  onTurnProfileFieldChange={handleTurnProfileFieldChange}
                />
              </div>
            </Tabs.Content>
            <Tabs.Content
              value="advanced"
              forceMount
              className={tabContentClass}
            >
              <div className="mx-auto w-full max-w-4xl space-y-3">
                <EvolutionSection form={form} onFieldChange={updateField} />
                <div className="border-border/60 flex flex-wrap items-center gap-2 border-t pt-4">
                  {versionInfo && (
                    <Badge
                      variant="secondary"
                      className="mr-auto gap-1 font-mono"
                    >
                      <IconTag className="size-3" />
                      {versionInfo.version}
                    </Badge>
                  )}
                  <Button variant="outline" size="sm" asChild>
                    <Link to="/config/raw">
                      <IconCode />
                      {t("pages.config.open_raw")}
                    </Link>
                  </Button>
                  {factoryResetButton}
                </div>
              </div>
            </Tabs.Content>
          </Tabs.Root>

          <footer className="bg-background border-border/60 shrink-0 border-t px-4 py-3 md:px-8">
            <div className="mx-auto flex w-full max-w-4xl flex-wrap items-center gap-2">
              {isDirty && (
                <p role="status" className="text-muted-foreground text-sm">
                  {t("pages.config.unsaved_changes")}
                </p>
              )}
              <div className="ml-auto flex shrink-0 gap-2">
                <Button
                  variant="outline"
                  onClick={handleReset}
                  disabled={!isDirty || saving}
                >
                  {t("pages.config.undo_changes")}
                </Button>
                <Button onClick={handleSave} disabled={!isDirty || saving}>
                  <IconDeviceFloppy className="size-4" />
                  {saving ? t("common.saving") : t("common.save")}
                </Button>
              </div>
            </div>
          </footer>
        </>
      )}
    </div>
  )
}
