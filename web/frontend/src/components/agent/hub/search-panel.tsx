import { IconLoader2 } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"

import type { UnavailableToolMessage } from "./tool-support"

export function SearchPanel({
  marketQuery,
  canSearchMarketplace,
  isMarketSearchInitialLoading,
  unavailableToolMessages,
  onMarketQueryChange,
  onSearchSubmit,
}: {
  marketQuery: string
  canSearchMarketplace: boolean
  isMarketSearchInitialLoading: boolean
  unavailableToolMessages: UnavailableToolMessage[]
  onMarketQueryChange: (value: string) => void
  onSearchSubmit: () => void
}) {
  const { t } = useTranslation()

  return (
    <div className="space-y-3">
      <form
        className="flex items-center gap-2"
        onSubmit={(event) => {
          event.preventDefault()
          onSearchSubmit()
        }}
      >
        <Input
          type="search"
          value={marketQuery}
          onChange={(event) => onMarketQueryChange(event.target.value)}
          placeholder={t("pages.agent.skills.marketplace_search_placeholder")}
          aria-label={t("pages.agent.skills.marketplace_title")}
          disabled={!canSearchMarketplace}
        />
        <Button
          type="submit"
          disabled={
            !canSearchMarketplace ||
            isMarketSearchInitialLoading ||
            marketQuery.trim() === ""
          }
        >
          {isMarketSearchInitialLoading && (
            <IconLoader2 className="size-4 animate-spin" />
          )}
          {t("pages.agent.skills.marketplace_search_action")}
        </Button>
      </form>

      {unavailableToolMessages.length ? (
        <div className="space-y-2">
          {unavailableToolMessages.map((item) => (
            <div
              key={item.key}
              className="rounded-xl border border-amber-200/80 bg-amber-50/70 px-4 py-3 text-left text-sm text-amber-900"
            >
              <div className="font-semibold">{item.label}</div>
              <div className="mt-1 leading-6">{item.message}</div>
            </div>
          ))}
        </div>
      ) : null}
    </div>
  )
}
