import { Outlet, createFileRoute, useRouterState } from "@tanstack/react-router"

import { ChannelOverviewPage } from "@/components/channels/channel-overview-page"

export const Route = createFileRoute("/channels")({
  component: ChannelsLayout,
})

function ChannelsLayout() {
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  })

  if (pathname === "/channels" || pathname === "/channels/") {
    return <ChannelOverviewPage />
  }

  return <Outlet />
}
