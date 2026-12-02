import {
  IconArrowLeft,
  IconAtom,
  IconChevronRight,
  IconListDetails,
  IconNotebook,
  IconPlug,
  IconServer,
  IconSettings,
  IconSparkles,
  IconTools,
} from "@tabler/icons-react"
import { Link, useRouterState } from "@tanstack/react-router"
import type { ComponentProps } from "react"
import { useTranslation } from "react-i18next"

import { ChatSessionList } from "@/components/chat/chat-session-list"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from "@/components/ui/sidebar"

const settingsGroups = [
  {
    label: "navigation.conversation_settings",
    items: [
      {
        title: "navigation.rules_and_memory",
        to: "/agent/settings",
        icon: IconNotebook,
      },
      { title: "navigation.models", to: "/models", icon: IconAtom },
      { title: "navigation.channels_group", to: "/channels", icon: IconPlug },
    ],
  },
  {
    label: "navigation.extensions",
    items: [
      { title: "navigation.skills", to: "/agent/skills", icon: IconSparkles },
      { title: "navigation.mcp", to: "/agent/mcp", icon: IconServer },
      { title: "navigation.tools", to: "/agent/tools", icon: IconTools },
    ],
  },
  {
    label: "navigation.device_management",
    items: [
      { title: "navigation.config", to: "/config", icon: IconSettings },
      { title: "navigation.logs", to: "/logs", icon: IconListDetails },
    ],
  },
] as const

export function AppSidebar(props: ComponentProps<typeof Sidebar>) {
  const { t } = useTranslation()
  const { isMobile, setOpenMobile } = useSidebar()
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  })
  const isChat = pathname === "/"

  const closeMobileSidebar = () => {
    if (isMobile) setOpenMobile(false)
  }

  return (
    <Sidebar
      {...props}
      className="bg-sidebar border-border/60 inset-y-14 bottom-0 h-auto border-r"
    >
      {isChat ? (
        <>
          <SidebarContent className="gap-0 overflow-hidden">
            <ChatSessionList onNavigate={closeMobileSidebar} />
          </SidebarContent>
          <SidebarFooter className="border-border/60 border-t">
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton
                  asChild
                  className="text-muted-foreground h-9 gap-2.5 px-2.5"
                  data-tour="models-nav"
                >
                  <Link to="/agent/settings" onClick={closeMobileSidebar}>
                    <IconSettings />
                    <span className="flex-1">{t("navigation.settings")}</span>
                    <IconChevronRight className="opacity-60" />
                  </Link>
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </SidebarFooter>
        </>
      ) : (
        <>
          <SidebarHeader className="border-border/60 border-b p-2.5">
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton
                  asChild
                  className="text-muted-foreground h-9 gap-2.5 px-2.5"
                >
                  <Link to="/" onClick={closeMobileSidebar}>
                    <IconArrowLeft />
                    <span>{t("navigation.back_to_chat")}</span>
                  </Link>
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </SidebarHeader>
          <SidebarContent>
            <nav aria-label={t("navigation.settings")} className="px-1 pt-2">
              {settingsGroups.map((group) => (
                <SidebarGroup key={group.label}>
                  <SidebarGroupLabel>{t(group.label)}</SidebarGroupLabel>
                  <SidebarGroupContent>
                    <SidebarMenu className="gap-0.5">
                      {group.items.map((item) => {
                        const active =
                          pathname === item.to ||
                          pathname.startsWith(item.to + "/") ||
                          (item.to === "/models" && pathname === "/credentials")
                        return (
                          <SidebarMenuItem key={item.to}>
                            <SidebarMenuButton
                              asChild
                              isActive={active}
                              className="text-muted-foreground h-9 gap-2.5 px-2.5"
                              data-tour={
                                item.to === "/models" ? "models-nav" : undefined
                              }
                            >
                              <Link to={item.to} onClick={closeMobileSidebar}>
                                <item.icon />
                                <span>{t(item.title)}</span>
                              </Link>
                            </SidebarMenuButton>
                          </SidebarMenuItem>
                        )
                      })}
                    </SidebarMenu>
                  </SidebarGroupContent>
                </SidebarGroup>
              ))}
            </nav>
          </SidebarContent>
        </>
      )}
      <SidebarRail />
    </Sidebar>
  )
}
