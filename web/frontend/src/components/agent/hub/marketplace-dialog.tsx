import { IconSearch } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"

import { ResultsPanel } from "./results-panel"
import { SearchPanel } from "./search-panel"
import { useHubMarketplace } from "./use-hub-marketplace"

export function MarketplaceDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const hub = useHubMarketplace(open)

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button variant="outline">
          <IconSearch className="size-4" />
          {t("pages.agent.skills.marketplace_open")}
        </Button>
      </DialogTrigger>
      <DialogContent className="flex max-h-[85dvh] flex-col gap-4 sm:max-w-3xl">
        <DialogHeader className="pr-8">
          <DialogTitle>{t("pages.agent.skills.marketplace_title")}</DialogTitle>
          <DialogDescription>
            {t("pages.agent.skills.marketplace_description")}
          </DialogDescription>
        </DialogHeader>
        <SearchPanel
          marketQuery={hub.marketQuery}
          canSearchMarketplace={hub.canSearchMarketplace}
          isMarketSearchInitialLoading={hub.isMarketSearchInitialLoading}
          unavailableToolMessages={
            hub.isToolsLoading ? [] : hub.unavailableToolMessages
          }
          onMarketQueryChange={hub.setMarketQuery}
          onSearchSubmit={hub.handleSearchSubmit}
        />
        <div className="min-h-0 overflow-y-auto" onScroll={hub.handleScroll}>
          {hub.isToolsLoading ? (
            <p role="status" className="text-muted-foreground py-4 text-sm">
              {t("labels.loading")}
            </p>
          ) : (
            <ResultsPanel
              canSearchMarketplace={hub.canSearchMarketplace}
              hasSubmittedQuery={hub.hasSubmittedQuery}
              submittedQuery={hub.submittedMarketQuery}
              marketResults={hub.marketResults}
              marketSearchError={hub.marketSearchError}
              isMarketSearchInitialLoading={hub.isMarketSearchInitialLoading}
              isMarketSearchLoadingMore={hub.isMarketSearchLoadingMore}
              canInstallFromMarketplace={hub.canInstallFromMarketplace}
              getInstalledSkill={hub.getInstalledSkill}
              isInstallPending={hub.isInstallPending}
              onInstall={hub.handleInstall}
              onViewInstalled={() => onOpenChange(false)}
            />
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
