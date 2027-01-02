import { useState, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PlanId, Purchase } from "@neokapi/bowrain-client";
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

/** The name of a plan, given by its id. */
export type PlanNames = (plan: PlanId) => string;

/** The purchases of a plan, the newest first, from which the owner can withdraw. */
export function planPurchases(purchases: Purchase[]): Purchase[] {
  // The trial and the first payment are of one subscription, and a withdrawal from either
  // ends it and pays back all of it.
  const plans = purchases.filter(({ kind }) => kind === "plan");
  return plans.length > 0 ? plans : purchases.filter(({ kind }) => kind === "trial");
}

/** What the owner gets when they end their plan or their trial now, and until which day. */
export function endNowText(purchase: Purchase, nameOf: PlanNames): string {
  if (isTrial(purchase)) return t("End the trial now. You have paid nothing.");
  const plan = planText(purchase, nameOf);
  const day = formatDay(purchase.withdrawUntil);
  return purchase.amount > 0
    ? t("End {plan} now and get {amount} back, until {day}", {
        plan,
        amount: formatMoney(purchase.amount, purchase.currency),
        day,
      })
    : t("End {plan} now, until {day}. You get no money back.", { plan, day });
}

/** Whether a purchase is a trial before its first payment. After it, a trial is a plan. */
export function isTrial({ kind, paid }: Purchase): boolean {
  return kind === "trial" && paid === 0;
}

/** How long the owner can withdraw from a purchase of credits, and what they get back. */
function withdrawText(purchase: Purchase): string {
  return [
    t("You can withdraw until {day}", { day: formatDay(purchase.withdrawUntil) }),
    purchase.amount > 0 &&
      t("{amount} back", { amount: formatMoney(purchase.amount, purchase.currency) }),
  ]
    .filter(Boolean)
    .join(" · ");
}

/** The statement of a withdrawal, which the person reads before they confirm it. */
export function WithdrawalFacts({
  purchase,
  nameOf,
  user,
}: {
  purchase: Purchase;
  nameOf: PlanNames;
  user?: Withdrawer;
}) {
  const money = (amount: number) => formatMoney(amount, purchase.currency);
  return (
    <dl className="divide-y divide-border text-sm">
      <Line label={t("Purchase")}>{purchaseText(purchase, nameOf)}</Line>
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
  /** Purchases of credits. EndPlanDialog has the one of the plan. */
  purchases: Purchase[];
  nameOf: PlanNames;
  user?: Withdrawer;
  busy: boolean;
  onWithdraw: (purchase: Purchase) => void;
}

/**
 * The purchases of a card from which the owner can withdraw, below what they bought. The
 * law gives a consumer 14 days for it, with a button that is easy to find all that time
 * and a second one that confirms.
 */
export function WithdrawRows({ purchases, nameOf, user, busy, onWithdraw }: WithdrawRowsProps) {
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
                purchase: purchaseText(purchase, nameOf),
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
                purchase: purchaseText(purchase, nameOf),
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
                {t("What is left of the credits is removed now. Your plan stays as it is.")}
              </DialogDescription>
            </DialogHeader>
            <WithdrawalFacts purchase={chosen} nameOf={nameOf} user={user} />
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
export function purchaseText(purchase: Purchase, nameOf: PlanNames): string {
  if (purchase.kind === "credit_pack") {
    return t("{credits} credits", { credits: formatCredits(purchase.credits) });
  }
  const plan = planText(purchase, nameOf);
  return isTrial(purchase) ? t("Trial of {plan}", { plan }) : plan;
}

function planText(purchase: Purchase, nameOf: PlanNames): string {
  return purchase.plan === undefined ? t("Plan") : nameOf(purchase.plan);
}
