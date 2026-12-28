import type { ReactNode } from "react";
import { SimpleTooltip, When } from "@neokapi/ui-primitives";
import { One, Other, Plural } from "@neokapi/i18n-react/runtime";
import type { ConnectorLastDelivery } from "../types/api";
import { AlertTriangle, Clock, GitPullRequest, Plug } from "./icons";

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

/** Whether the time of a sync is one: the server sends the zero time before the first. */
const syncedBefore = (at?: string) => !!at && new Date(at).getTime() > 0;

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
export function ConnectorDelivery({
  connector: c,
  children,
}: {
  connector: DeliveryConnectorStatus;
  /** What the page adds below, such as the files its syncs left unread. */
  children?: ReactNode;
}) {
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
        {children}
      </div>
    </div>
  );
}
