// What a context card says about the bulk operation that brought its item
// in: the one line on the card and the summary at the top of the origin
// sheet. The server names the operation; these choose the words for it.
import type { ContextCard, ContextOrigin } from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";

import { contextCardId } from "./contextDeck";

/** The line a card shows for its origin: where the item came from. */
export function originLine(origin: ContextOrigin): string {
  if (origin.kind === "voice_edit") return t("Voice profile edited");
  const from = t("Imported from {path}", { path: origin.path ?? "" });
  if (origin.kind !== "import" || !origin.count) return from;
  const items = t("{count, plural, one {{count, number} item} other {{count, number} items}}", {
    count: origin.count,
  });
  return `${from} · ${items}`;
}

/** The sentence at the top of the origin sheet: what the operation did. */
export function originSummary(origin: ContextOrigin): string {
  if (origin.kind === "voice_edit") {
    return t("Edited the voice profile {profile}", { profile: origin.profile ?? "" });
  }
  const count = origin.count ?? 0;
  switch (origin.source) {
    case "terms":
      return t(
        "{count, plural, one {Added 1 concept to this project's terms} other {Added {count, number} concepts to this project's terms}}",
        { count },
      );
    case "memory":
      return t(
        "{count, plural, one {Added 1 content-memory entry} other {Added {count, number} content-memory entries}}",
        { count },
      );
    case "decisions":
      return t(
        "{count, plural, one {Added 1 recorded decision} other {Added {count, number} recorded decisions}}",
        { count },
      );
    case "voice":
      return t("Read a voice profile from a file");
    default:
      return t("Read a context file");
  }
}

/** Whether a sibling in the origin listing is the card the sheet was opened from. */
export function isCurrentCard(sibling: ContextCard, current: ContextCard | null): boolean {
  return current !== null && contextCardId(sibling) === contextCardId(current);
}
