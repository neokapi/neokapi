import {
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  cn,
  LocaleLabel,
  SimpleTooltip,
  When,
} from "@neokapi/ui-primitives";
import { One, Other, Plural } from "@neokapi/i18n-react/runtime";
import type { ConnectorLastDelivery, LocaleTranslationStats } from "../types/api";
import { AlertTriangle, ArrowRight, Clock, GitPullRequest, Plug } from "./icons";

import { ShipStateBadge, termsNotGoverned } from "./ShipStateBadge";

/**
 * DeliveryPanel is the read-only "what can I ship, and where did it go" card:
 * per-locale ship state plus, for each connector, its last sync, the most
 * recent sync failure, and how the last delivery of translations went. It renders data the caller already fetched —
 * the dashboard stats' locale slice and the connector status adapter results —
 * and only navigates via the provided callbacks.
 */

/** One connector's delivery status, from the connector status adapter call. */
export interface DeliveryConnectorStatus {
  id: string;
  /** Display name (caller falls back to the connector id when unnamed). */
  name: string;
  /** RFC3339 time of the last successful sync; empty = never synced. */
  lastSync?: string;
  /** Most recent sync failure, cleared by the next successful sync. */
  lastError?: string;
  /** How the last delivery to the repository went; absent before the first. */
  lastDelivery?: ConnectorLastDelivery;
}

export interface DeliveryPanelProps {
  /** Per-locale stats (with ship states) from the translation dashboard. */
  localeStats: LocaleTranslationStats[];
  /** Connector delivery statuses; undefined while loading, [] when none. */
  connectors?: DeliveryConnectorStatus[];
  /** Navigate to the connectors panel. */
  onOpenConnectors?: () => void;
  /** Navigate to the review surface; shown while any locale awaits review. */
  onOpenReview?: () => void;
  className?: string;
}

/** Whether the time of a sync is one: the server sends the zero time before the first. */
const syncedBefore = (at?: string) => !!at && new Date(at).getTime() > 0;

/**
 * A locale awaits review while some translated block has no review decision.
 * Requires ship-state data: legacy servers without it cannot say either way,
 * so the review link stays hidden rather than guessing.
 */
function pendingReview(ls: LocaleTranslationStats): boolean {
  return ls.ship_state !== undefined && ls.translated_blocks > (ls.approved_blocks ?? 0);
}

function DeliveryOutcome({ delivery }: { delivery: ConnectorLastDelivery }) {
  const { files, leftOut, leftOutPaths } = delivery;
  return (
    <div data-testid="last-delivery" className="text-muted-foreground mt-0.5 space-y-0.5">
      <SimpleTooltip content={new Date(delivery.at).toLocaleString()}>
        {delivery.outcome === "failed" ? (
          <span className="text-destructive flex items-center gap-1">
            <AlertTriangle className="size-3 shrink-0" />
            <span>The last delivery failed</span>
          </span>
        ) : (
          <span className="flex items-center gap-1">
            <GitPullRequest className="size-3 shrink-0" />
            {delivery.outcome === "unchanged" ? (
              <span>Nothing new to deliver</span>
            ) : (
              <span>
                <Plural count={files}>
                  <One>{files} file delivered</One>
                  <Other>{files} files delivered</Other>
                </Plural>
              </span>
            )}
          </span>
        )}
      </SimpleTooltip>
      {leftOut > 0 && (
        <SimpleTooltip content={leftOutPaths.join(", ")}>
          <span className="flex min-w-0 items-baseline gap-1">
            <span className="shrink-0">
              <Plural count={leftOut}>
                <One>{leftOut} file left out:</One>
                <Other>{leftOut} files left out:</Other>
              </Plural>
            </span>
            <span className="truncate font-mono">{leftOutPaths.join(", ")}</span>
          </span>
        </SimpleTooltip>
      )}
    </div>
  );
}

/** Where a connector stands: its last sync, what failed, and its last delivery. */
export function ConnectorDelivery({ connector: c }: { connector: DeliveryConnectorStatus }) {
  return (
    <div className="flex items-start gap-2 text-xs">
      <Plug className="text-muted-foreground mt-0.5 size-3.5 shrink-0" />
      <div className="min-w-0 flex-1">
        <span className="text-foreground block truncate font-medium" translate="no">
          {c.name}
        </span>
        <span className="text-muted-foreground inline-flex items-center gap-1">
          <Clock className="size-3" />
          {syncedBefore(c.lastSync) ? (
            <span>
              Synced <When iso={c.lastSync!} relative />
            </span>
          ) : (
            <span>Never synced</span>
          )}
        </span>
        {c.lastError && (
          <SimpleTooltip content={c.lastError}>
            <span className="text-destructive mt-0.5 flex items-center gap-1">
              <AlertTriangle className="size-3 shrink-0" />
              <span className="truncate">{c.lastError}</span>
            </span>
          </SimpleTooltip>
        )}
        {c.lastDelivery && <DeliveryOutcome delivery={c.lastDelivery} />}
      </div>
    </div>
  );
}

export function DeliveryPanel({
  localeStats,
  connectors,
  onOpenConnectors,
  onOpenReview,
  className,
}: DeliveryPanelProps) {
  const anyPendingReview = localeStats.some(pendingReview);

  return (
    <Card data-testid="delivery-panel" className={cn("gap-3", className)}>
      <CardHeader className="pb-0">
        <CardTitle className="text-sm">Delivery</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {/* Per-locale ship states */}
        <ul className="space-y-1.5">
          {localeStats.map((ls) => {
            const pct = Math.round(ls.percentage);
            return (
              <li key={ls.locale} className="flex items-center justify-between gap-2 text-sm">
                <LocaleLabel locale={ls.locale} displayName={ls.display_name} hideCode />
                {ls.ship_state ? (
                  <ShipStateBadge
                    state={ls.ship_state}
                    approvedBlocks={ls.approved_blocks}
                    totalBlocks={ls.total_blocks}
                    failingChecks={ls.failing_checks}
                    staleAwaitingDraft={ls.stale_awaiting_draft_blocks}
                    staleAwaitingReview={ls.stale_awaiting_review_blocks}
                    rejectedAwaitingDraft={ls.rejected_awaiting_draft_blocks}
                    rejectedAwaitingPerson={ls.rejected_awaiting_person_blocks}
                    termsNotCheckedBlocks={ls.terms_not_checked_blocks}
                    checkPendingBlocks={ls.check_pending_blocks}
                    termsNotGoverned={termsNotGoverned(ls)}
                  />
                ) : (
                  <span className="text-muted-foreground text-xs">{pct}%</span>
                )}
              </li>
            );
          })}
          {localeStats.length === 0 && (
            <li className="text-muted-foreground text-xs">No target languages configured.</li>
          )}
        </ul>

        {/* Delivered where/when */}
        <div className="border-border/60 space-y-1.5 border-t pt-3">
          {(connectors ?? []).map((c) => (
            <ConnectorDelivery key={c.id} connector={c} />
          ))}
          {connectors !== undefined && connectors.length === 0 && (
            <p className="text-muted-foreground text-xs">No connectors deliver this project yet.</p>
          )}
        </div>

        {/* Read-only navigation */}
        <div className="flex flex-wrap items-center gap-2">
          {onOpenConnectors && (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 px-2 text-xs"
              onClick={onOpenConnectors}
              data-testid="delivery-open-connectors"
            >
              Connectors
              <ArrowRight className="size-3" />
            </Button>
          )}
          {anyPendingReview && onOpenReview && (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 px-2 text-xs"
              onClick={onOpenReview}
              data-testid="delivery-open-review"
            >
              Review pending translations
              <ArrowRight className="size-3" />
            </Button>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
