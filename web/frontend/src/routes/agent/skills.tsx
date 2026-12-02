import { createFileRoute } from "@tanstack/react-router"

import { SkillsPage } from "@/components/agent/skills/skills-page"

export const Route = createFileRoute("/agent/skills")({
  validateSearch: (search): { discover?: boolean } =>
    search.discover === true ? { discover: true } : {},
  component: AgentSkillsRoute,
})

function AgentSkillsRoute() {
  const { discover } = Route.useSearch()
  const navigate = Route.useNavigate()

  return (
    <SkillsPage
      marketplaceOpen={discover === true}
      onMarketplaceOpenChange={(open) => {
        void navigate({ search: open ? { discover: true } : {}, replace: true })
      }}
    />
  )
}
