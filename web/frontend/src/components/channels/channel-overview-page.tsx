import {
  IconBrandChrome,
  IconBrandDingtalk,
  IconBrandDiscord,
  IconBrandLine,
  IconBrandMatrix,
  IconBrandQq,
  IconBrandSlack,
  IconBrandTelegram,
  IconBrandWechat,
  IconBrandWhatsapp,
  IconCamera,
  IconChevronRight,
  IconMessages,
  IconPlug,
  IconRobot,
} from "@tabler/icons-react"
import { useQuery } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import type { ComponentType } from "react"
import { useTranslation } from "react-i18next"

import {
  type SupportedChannel,
  getAppConfig,
  getChannelsCatalog,
} from "@/api/channels"
import { getChannelDisplayName } from "@/components/channels/channel-display-name"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"

function IconLark({ className }: { className?: string }) {
  return (
    <span
      className={className}
      aria-hidden
      style={{
        display: "inline-block",
        backgroundColor: "currentColor",
        mask: "url(/lark.svg) center / contain no-repeat",
      }}
    />
  )
}

const channelIcons: Record<string, ComponentType<{ className?: string }>> = {
  telegram: IconBrandTelegram,
  discord: IconBrandDiscord,
  slack: IconBrandSlack,
  feishu: IconLark,
  dingtalk: IconBrandDingtalk,
  line: IconBrandLine,
  qq: IconBrandQq,
  weixin: IconBrandWechat,
  wecom: IconBrandWechat,
  whatsapp: IconBrandWhatsapp,
  whatsapp_native: IconBrandWhatsapp,
  matrix: IconBrandMatrix,
  maixcam: IconCamera,
  onebot: IconRobot,
  pico: IconBrandChrome,
  irc: IconMessages,
}

function asRecord(value: unknown): Record<string, unknown> {
  if (value && typeof value === "object" && !Array.isArray(value)) {
    return value as Record<string, unknown>
  }
  return {}
}

function isChannelEnabled(
  channel: SupportedChannel,
  channelsConfig: Record<string, unknown>,
): boolean {
  const channelConfig = asRecord(channelsConfig[channel.config_key])
  if (channelConfig.enabled !== true) return false

  const usesNative =
    (asRecord(channelConfig.settings).use_native ??
      channelConfig.use_native) === true
  if (channel.name === "whatsapp_native") return usesNative
  if (channel.name === "whatsapp") return !usesNative
  return true
}

export function ChannelOverviewPage() {
  const { t, i18n } = useTranslation()
  const overview = useQuery({
    queryKey: ["channel-overview"],
    queryFn: async () => {
      const [catalog, config] = await Promise.all([
        getChannelsCatalog(),
        getAppConfig(),
      ])
      return { channels: catalog.channels, config }
    },
    refetchOnMount: "always",
  })
  const { config, channels } = overview.data ?? {}
  const channelConfig = asRecord(config?.channel_list ?? config?.channels)
  const items = (channels ?? [])
    .map((channel) => ({
      key: channel.name,
      title: getChannelDisplayName(channel, t),
      icon: channelIcons[channel.name] ?? IconPlug,
      enabled: isChannelEnabled(channel, channelConfig),
    }))
    .sort((a, b) => a.title.localeCompare(b.title, i18n.resolvedLanguage))
  const groups = [
    {
      title: t("channels.overview.enabled"),
      items: items.filter((item) => item.enabled),
    },
    {
      title: t("channels.overview.available"),
      items: items.filter((item) => !item.enabled),
    },
  ]

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title={t("navigation.channels_group")}
        className="border-border/60 border-b px-4 pt-0 md:px-6"
      />
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-6 md:px-8">
        <div className="mx-auto w-full max-w-3xl space-y-6">
          <p className="text-muted-foreground text-sm">
            {t("channels.overview.description")}
          </p>
          {overview.isPending && (
            <p role="status" className="text-muted-foreground text-sm">
              {t("labels.loading")}
            </p>
          )}
          {overview.isError && (
            <div className="space-y-3">
              <p role="alert" className="text-destructive text-sm">
                {t("channels.loadError")}
              </p>
              <Button
                variant="outline"
                size="sm"
                onClick={() => void overview.refetch()}
              >
                {t("channels.overview.retry")}
              </Button>
            </div>
          )}
          {overview.isSuccess && items.length === 0 && (
            <p className="text-muted-foreground text-sm">
              {t("channels.overview.empty")}
            </p>
          )}
          {overview.isSuccess &&
            groups.map((group) =>
              group.items.length > 0 ? (
                <section key={group.title} className="space-y-2">
                  <h3 className="text-muted-foreground px-1 text-xs font-medium">
                    {group.title}
                  </h3>
                  <ul className="grid gap-2 sm:grid-cols-2">
                    {group.items.map((item) => (
                      <li key={item.key} className="min-w-0">
                        <Link
                          to="/channels/$name"
                          params={{ name: item.key }}
                          className="bg-card border-border/60 hover:bg-accent/70 focus-visible:ring-ring flex h-12 min-w-0 items-center gap-3 rounded-lg border px-3 text-sm transition-colors focus-visible:ring-2 focus-visible:outline-none"
                        >
                          <item.icon className="text-muted-foreground size-4.5 shrink-0" />
                          <span className="min-w-0 flex-1 truncate">
                            {item.title}
                          </span>
                          <IconChevronRight className="text-muted-foreground/80 size-4 shrink-0" />
                        </Link>
                      </li>
                    ))}
                  </ul>
                </section>
              ) : null,
            )}
        </div>
      </div>
    </div>
  )
}
