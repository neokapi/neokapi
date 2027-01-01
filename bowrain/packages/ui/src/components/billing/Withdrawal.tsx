import { useState, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { Purchase } from "@neokapi/bowrain-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { formatCredits, formatDay, formatMoney } from "./format";

/** The person who withdraws, and gets the confirmation. */
export interface Withdrawer {
  name?: string;
  email: string;
}

/** The purchases of a plan, the newest first, from which the owner can withdraw. */
export function planPurchases(purchases: Purchase[]): Purchase[] {
  // The trial and the first payment are of one subscription, and a withdrawal from either
  // ends it and pays back all of it.
  const plans = purchases.filter(({ kind }) => kind === "plan");
  return plans.length > 0 ? plans : purchases.filter(({ kind }) => kind === "trial");
}

/** How long the owner can withdraw, and what they get back. */
export function withdrawText(purchase: Purchase): string {
  return [
    t("You can withdraw until {day}", { day: formatDay(purchase.withdrawUntil) }),
    purchase.amount > 0 &&
      t("{amount} back", { amount: formatMoney(purchase.amount, purchase.currency) }),
  ]
    .filter(Boolean)
    .join(" · ");
}

/** The statement of a withdrawal, which the person reads before they confirm it. */
export function WithdrawalFacts({ purchase, user }: { purchase: Purchase; user?: Withdrawer }) {
  const money = (amount: number) => formatMoney(amount, purchase.currency);
  return (
    <dl className="divide-y divide-border text-sm">
      <Line label={t("Purchase")}>{purchaseText(purchase)}</Line>
      <Line label={t("Bought on")}>{formatDay(purchase.boughtAt)}</Line>
      {purchase.amount < purchase.paid && (
        <>
          <Line label={t("You paid")}>
            <span className="tabular-nums">{money(purchase.paid)}</span>
          </Line>
          <Line label={t("Used credits")}>
            <span className="tabular-nums">{money(purchase.amount - purchase.paid)}</span>
            <span className="block text-[11px] text-muted-foreground">
              {t("{credits} credits of this purchase", {
                credits: formatCredits(purchase.usedCredits),
              })}
            </span>
          </Line>
        </>
      )}
      {purchase.paid > 0 && (
        <Line label={t("You get back")}>
          <span className="tabular-nums">{money(purchase.amount)}</span>
          <span className="block text-[11px] text-muted-foreground">
            {t("With the VAT, in the currency that you paid in")}
          </span>
        </Line>
      )}
      {user?.name && <Line label={t("Your name")}>{user.name}</Line>}
      {user && <Line label={t("Confirmation to")}>{user.email}</Line>}
    </dl>
  );
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_minmax(0,1fr)] gap-4 py-2.5">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="break-words">{children}</dd>
    </div>
  );
}

export interface WithdrawRowsProps {
  /** Purchases of seats or of credits. EndPlanDialog has the one of the plan. */
  purchases: Purchase[];
  user?: Withdrawer;
  busy: boolean;
  onWithdraw: (purchase: Purchase) => void;
}

/**
 * The purchases of a card from which the owner can withdraw, below what they bought. The
 * law gives a consumer 14 days for it, with a button that is easy to find all that time
 * and a second one that confirms.
 */
export function WithdrawRows({ purchases, user, busy, onWithdraw }: WithdrawRowsProps) {
  const [open, setOpen] = useState(false);
  // It stays while the dialog closes.
  const [chosen, setChosen] = useState<Purchase | null>(null);
  if (purchases.length === 0) return null;
  return (
    <div className="border-t border-border" data-testid="withdraw">
      <ul className="divide-y divide-border">
        {purchases.map((purchase) => (
          <li key={purchase.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
            <div className="min-w-0 text-sm">
              {t("{purchase}, bought on {day}", {
                purchase: purchaseText(purchase),
                day: formatDay(purchase.boughtAt),
              })}
              <span className="block text-[11px] text-muted-foreground">
                {withdrawText(purchase)}
              </span>
            </div>
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              aria-label={t("Withdraw from purchase: {purchase}", {
                purchase: purchaseText(purchase),
              })}
              onClick={() => {
                setChosen(purchase);
                setOpen(true);
              }}
            >
              {t("Withdraw from purchase")}
            </Button>
          </li>
        ))}
      </ul>
      {chosen && (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t("Withdraw from this purchase?")}</DialogTitle>
              <DialogDescription>
                {chosen.kind === "seats"
                  ? t(
                      "The seats and what is left of their credits are removed now. Your subscription goes on.",
                    )
                  : t("What is left of the credits is removed now. Your plan stays as it is.")}
              </DialogDescription>
            </DialogHeader>
            <WithdrawalFacts purchase={chosen} user={user} />
            <DialogFooter className="gap-4">
              <Button variant="outline" onClick={() => setOpen(false)}>
                {t("Keep the purchase")}
              </Button>
              <Button
                variant="destructive"
                onClick={() => {
                  setOpen(false);
                  onWithdraw(chosen);
                }}
              >
                {t("Confirm withdrawal")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

/** What was bought. */
export function purchaseText(purchase: Purchase): string {
  switch (purchase.kind) {
    case "trial":
    case "plan":
      // After its first payment, a trial is a plan like any other.
      if (purchase.kind === "trial" && purchase.paid === 0) return t("Trial of Team");
      return t("{count, plural, one {Team, # seat} other {Team, # seats}}", {
        count: purchase.seats,
      });
    case "seats":
      return t("{count, plural, one {# added seat} other {# added seats}}", {
        count: purchase.seats,
      });
    case "credit_pack":
      return t("{credits} credits", { credits: formatCredits(purchase.credits) });
  }
}
