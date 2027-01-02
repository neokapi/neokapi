import { useId, useState } from "react";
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
import { formatDay, formatMoney } from "./format";
import { WithdrawalFacts, isTrial, type PlanNames, type Withdrawer } from "./Withdrawal";

interface EndPlanProps {
  /** What the person pressed: the button that cancels, or the one that withdraws. */
  act: "cancel" | "withdraw";
  /** The name of the plan. */
  plan: string;
  nameOf: PlanNames;
  trial: boolean;
  /** The last day after a cancellation. Without one, a cancellation counts at once. */
  lastDay?: string;
  /** The purchase to withdraw from, while the owner can. */
  purchase?: Purchase;
  user?: Withdrawer;
  onClose: () => void;
  onCancel: () => void;
  onWithdraw: (purchase: Purchase) => void;
}

/**
 * The end of a plan or a trial. Who cancels chooses between the last day and now, and now
 * is a withdrawal with the money back. Who withdraws only confirms it, as the law has it.
 */
export function EndPlanDialog({ open, ...props }: EndPlanProps & { open: boolean }) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && props.onClose()}>
      <DialogContent className="sm:max-w-md">
        <EndPlan {...props} />
      </DialogContent>
    </Dialog>
  );
}

function EndPlan({
  act,
  plan,
  nameOf,
  trial,
  lastDay,
  purchase,
  user,
  onClose,
  onCancel,
  onWithdraw,
}: EndPlanProps) {
  const name = useId();
  const choices = act === "cancel" && purchase !== undefined && lastDay !== undefined;
  // Without a last day both end the plan at once, and only a withdrawal pays back.
  const [now, setNow] = useState(!choices);
  const withdrawal = now ? purchase : undefined;
  const keeps = trial
    ? t("You keep your trial until then, and you pay nothing.")
    : t("You keep {plan} until then, and no payment follows.", { plan });
  return (
    <>
      <DialogHeader>
        <DialogTitle>
          {act === "withdraw"
            ? t("Withdraw from the contract?")
            : trial
              ? t("Cancel your trial?")
              : t("Cancel {plan}?", { plan })}
        </DialogTitle>
        <DialogDescription>
          {t("After the end, the workspace is read-only until you subscribe. Nothing is deleted.")}
        </DialogDescription>
      </DialogHeader>
      {choices ? (
        <fieldset className="space-y-2">
          <legend className="mb-2 text-sm font-medium">{t("When does it end?")}</legend>
          <Choice
            name={name}
            checked={!now}
            onChoose={() => setNow(false)}
            label={t("On {day}", { day: formatDay(lastDay) })}
          >
            {keeps}
          </Choice>
          <Choice
            name={name}
            checked={now}
            onChoose={() => setNow(true)}
            label={
              purchase.amount > 0
                ? t("Now, with {amount} back", {
                    amount: formatMoney(purchase.amount, purchase.currency),
                  })
                : t("Now")
            }
          >
            {atOnce(purchase)}
          </Choice>
        </fieldset>
      ) : (
        <p className="text-sm">
          {withdrawal
            ? atOnce(withdrawal)
            : lastDay
              ? `${t("It ends on {day}.", { day: formatDay(lastDay) })} ${keeps}`
              : t("It ends now.")}
        </p>
      )}
      {withdrawal && <WithdrawalFacts purchase={withdrawal} nameOf={nameOf} user={user} />}
      <DialogFooter className="gap-4">
        <Button variant="outline" onClick={onClose}>
          {t("Keep {plan}", { plan })}
        </Button>
        <Button
          variant="destructive"
          onClick={() => (withdrawal ? onWithdraw(withdrawal) : onCancel())}
        >
          {withdrawal ? t("Confirm withdrawal") : trial ? t("Cancel trial") : t("Cancel plan")}
        </Button>
      </DialogFooter>
    </>
  );
}

function atOnce(purchase: Purchase): string {
  return isTrial(purchase)
    ? t("You withdraw from the contract. The trial and its credits end at once.")
    : t("You withdraw from the contract. The plan and its credits end at once.");
}

function Choice({
  name,
  checked,
  onChoose,
  label,
  children,
}: {
  name: string;
  checked: boolean;
  onChoose: () => void;
  label: string;
  children: string;
}) {
  const ids = { label: useId(), text: useId() };
  return (
    <label className="flex cursor-pointer gap-3 rounded-lg border border-border p-3 text-sm has-checked:border-primary has-checked:bg-primary/5 has-focus-visible:ring-2 has-focus-visible:ring-ring">
      <input
        type="radio"
        name={name}
        checked={checked}
        onChange={onChoose}
        aria-labelledby={ids.label}
        aria-describedby={ids.text}
        className="mt-0.5 size-4 shrink-0 accent-primary outline-none dark:scheme-dark"
      />
      <span>
        <span id={ids.label} className="block font-medium">
          {label}
        </span>
        <span id={ids.text} className="block text-muted-foreground">
          {children}
        </span>
      </span>
    </label>
  );
}
