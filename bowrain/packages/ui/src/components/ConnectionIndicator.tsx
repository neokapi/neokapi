import { Button } from "@neokapi/ui-primitives";
import { Loader2, RefreshCw, WifiOff } from "./icons";

/**
 * The states the desktop backend reports for its server connection.
 * "connecting" is the first connection, made from the sign-in screen;
 * "reconnecting" is an attempt under way while the app is offline.
 */
export type ConnectionState =
  | "disconnected"
  | "connecting"
  | "connected"
  | "offline"
  | "reconnecting";

export interface ConnectionIndicatorProps {
  /** Undefined on the web, where there is no working copy to be offline from. */
  connectionState?: ConnectionState;
  /** Ask the backend to attempt a reconnection now. */
  onRetryConnection?: () => void;
}

/**
 * The chrome's account of the server connection: whether the app is offline,
 * and whether an attempt to get back is in flight. A connected app shows
 * nothing here.
 */
export function ConnectionIndicator({
  connectionState,
  onRetryConnection,
}: ConnectionIndicatorProps) {
  // While an attempt is under way the app is still offline, and the attempt
  // takes the place of Retry.
  const isReconnecting = connectionState === "reconnecting";
  const isOffline = connectionState === "offline" || isReconnecting;
  if (!isOffline) return null;

  return (
    <span
      className="flex items-center gap-1 text-xs text-warning-ink"
      data-testid="connection-offline"
    >
      <WifiOff className="size-3" />
      <span>Offline</span>
      {isReconnecting && (
        <span
          className="flex items-center gap-1 text-muted-foreground"
          data-testid="connection-reconnecting"
        >
          <Loader2 className="size-3 animate-spin" />
          <span>Reconnecting</span>
        </span>
      )}
      {!isReconnecting && onRetryConnection && (
        <Button
          variant="ghost"
          size="sm"
          className="h-5 gap-1 px-1.5 text-xs"
          onClick={onRetryConnection}
          data-testid="connection-retry"
        >
          <RefreshCw className="size-3" />
          Retry
        </Button>
      )}
    </span>
  );
}
