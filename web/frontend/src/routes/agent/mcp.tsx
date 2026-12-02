import { createFileRoute } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"

import { ToolSettingsForm } from "@/components/agent/tool-settings-form"
import { PageHeader } from "@/components/page-header"

export const Route = createFileRoute("/agent/mcp")({
  component: MCPPage,
})

function MCPPage() {
  const { t } = useTranslation()
  return (
    <div className="flex h-full flex-col">
      <PageHeader title={t("navigation.mcp")} />
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 md:px-8">
        <div className="mx-auto w-full max-w-4xl">
          <ToolSettingsForm section="mcp" />
        </div>
      </div>
    </div>
  )
}
