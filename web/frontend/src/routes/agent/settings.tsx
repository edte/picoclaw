import { createFileRoute } from "@tanstack/react-router"

import { WorkspaceSettingsPage } from "@/components/agent/workspace-settings-page"

export const Route = createFileRoute("/agent/settings")({
  component: WorkspaceSettingsPage,
})
