// What signing out discards. It clears the device's cache, and with it the
// decisions that wait to be sent and the words of a correction that the server
// did not accept, so the app asks first and says what would go.
import { t } from "@neokapi/i18n-react/runtime";
import type { QueryClient } from "@tanstack/react-query";

import { keepsWords, queuedDecisions, readNotices } from "./decisions";

/** The question to ask before signing out, or undefined when nothing would be lost. */
export function discardedBySignOut(
  qc: QueryClient,
): { title: string; message: string } | undefined {
  const queued = queuedDecisions(qc).length;
  const kept = readNotices(qc).filter(keepsWords).length;
  if (queued + kept === 0) return undefined;
  const lost: string[] = [];
  if (queued > 0) {
    lost.push(
      t(
        "{count, plural, one {{count, number} decision has not reached the server. Signing out discards it.} other {{count, number} decisions have not reached the server. Signing out discards them.}}",
        { count: queued },
      ),
    );
  }
  if (kept > 0) {
    lost.push(
      t(
        "{count, plural, one {{count, number} correction was not saved. Signing out discards your words.} other {{count, number} corrections were not saved. Signing out discards your words.}}",
        { count: kept },
      ),
    );
  }
  return {
    title: queued > 0 ? t("Decisions not sent") : t("Corrections not saved"),
    message: lost.join("\n\n"),
  };
}
