import { useId, useState, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { Purchase } from "@neokapi/bowrain-client";
import {
  Button,
  Card,
  CardContent,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  SectionHeading,
} from "@neokapi/ui-primitives";
import { Fact } from "./Fact";
import { formatCredits, formatDay, formatMoney } from "./format";

export interface WithdrawSectionProps {
  purchases: Purchase[];
  /** The person who withdraws, and gets the confirmation. */
  user?: { name?: string; email: string };
  busy: boolean;
  onWithdraw: (purchase: Purchase) => void;
}

/**
 * The purchases from which the owner can withdraw. The law gives a consumer 14 days for
 * it, with a button that is easy to find all that time and a second one that confirms.
 */
export function WithdrawSection({ purchases, user, busy, onWithdraw }: WithdrawSectionProps) {
  const heading = useId();
  const [open, setOpen] = useState(false);
  // It stays while the dialog closes.
  const [chosen, setChosen] = useState<Purchase | null>(null);
  return (
    <section aria-labelledby={heading} className="space-y-3" data-testid="withdraw">
      <SectionHeading>
        <span id={heading}>{t("Withdraw from a purchase")}</span>
      </SectionHeading>
      <Card>
        <CardContent>
          <p className="text-[11px] text-muted-foreground">
            {t(
              "You can withdraw for 14 days after a purchase, without a reason. You get your money back, without the price of the credits that you have used.",
            )}
          </p>
          <dl className="divide-y divide-border">
            {purchases.map((purchase) => (
              <Fact
                key={purchase.id}
                label={purchaseText(purchase)}
                help={t("You can withdraw until {day}", { day: formatDay(purchase.withdrawUntil) })}
                action={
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
                }
              >
                {t("Bought on {day}", { day: formatDay(purchase.boughtAt) })}
              </Fact>
            ))}
          </dl>
        </CardContent>
      </Card>
      {chosen && (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t("Withdraw from this purchase?")}</DialogTitle>
              <DialogDescription>{consequence(chosen)}</DialogDescription>
            </DialogHeader>
            <dl className="divide-y divide-border text-sm">
              <Line label={t("Purchase")}>{purchaseText(chosen)}</Line>
              <Line label={t("Bought on")}>{formatDay(chosen.boughtAt)}</Line>
              {chosen.amount < chosen.paid && (
                <>
                  <Line label={t("You paid")}>
                    <span className="tabular-nums">
                      {formatMoney(chosen.paid, chosen.currency)}
                    </span>
                  </Line>
                  <Line label={t("Used credits")}>
                    <span className="tabular-nums">
                      {formatMoney(chosen.amount - chosen.paid, chosen.currency)}
                    </span>
                    <span className="block text-[11px] text-muted-foreground">
                      {t("{credits} credits of this purchase", {
                        credits: formatCredits(chosen.usedCredits),
                      })}
                    </span>
                  </Line>
                </>
              )}
              {chosen.kind !== "trial" && (
                <Line label={t("You get back")}>
                  <span className="tabular-nums">
                    {formatMoney(chosen.amount, chosen.currency)}
                  </span>
                  <span className="block text-[11px] text-muted-foreground">
                    {t("With the VAT, in the currency that you paid in")}
                  </span>
                </Line>
              )}
              {user?.name && <Line label={t("Your name")}>{user.name}</Line>}
              {user && <Line label={t("Confirmation to")}>{user.email}</Line>}
            </dl>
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
    </section>
  );
}

/** One line of the withdrawal that the person confirms. */
function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_minmax(0,1fr)] gap-4 py-2.5">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="break-words">{children}</dd>
    </div>
  );
}

function purchaseText(purchase: Purchase): string {
  switch (purchase.kind) {
    case "trial":
      return t("Trial of Team");
    case "plan":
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

/** What a withdrawal changes. */
function consequence({ kind }: Purchase): string {
  switch (kind) {
    case "trial":
      return t(
        "Your trial ends now, and no payment follows. The workspace is read-only until you subscribe. Nothing is deleted.",
      );
    case "plan":
      return t(
        "Your subscription and its credits end now. The workspace is read-only until you subscribe again. Nothing is deleted.",
      );
    case "seats":
      return t(
        "The seats and what is left of their credits are removed now. Your subscription goes on.",
      );
    case "credit_pack":
      return t("What is left of the credits is removed now. Your plan stays as it is.");
  }
}
