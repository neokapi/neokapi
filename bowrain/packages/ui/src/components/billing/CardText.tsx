import { t } from "@neokapi/i18n-react/runtime";
import type { PaymentCard } from "@neokapi/bowrain-client";

/** The card for the payments: its brand, its last digits, and when it expires. */
export function CardText({ card }: { card: PaymentCard }) {
  const expiry =
    card.expMonth && card.expYear
      ? `${String(card.expMonth).padStart(2, "0")}/${card.expYear}`
      : undefined;
  return (
    <span className="flex flex-wrap items-baseline gap-x-3">
      <span className="capitalize">{card.brand.replace(/_/g, " ")}</span>
      {card.last4 && (
        <span className="tabular-nums">
          <span aria-hidden>•••• </span>
          <span className="sr-only">{t("ending in")} </span>
          {card.last4}
        </span>
      )}
      {expiry && (
        <span className="text-[11px] text-muted-foreground tabular-nums">
          {t("Expires {date}", { date: expiry })}
        </span>
      )}
    </span>
  );
}
