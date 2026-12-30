import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  ErrorNotice,
  FieldsShape,
} from "@neokapi/ui";
import { capture } from "../analytics";
import { getPayment, setPayment, type PaymentState } from "../api";

const QUERY = ["admin", "payment"];

/** The steps around the switch: the keys, a first payment, the website and the days after. */
const CHECKLIST = "https://github.com/neokapi/neokapi/blob/main/docs/internals/opening-payment.md";

function ChecklistLink() {
  return (
    <a
      href={CHECKLIST}
      target="_blank"
      rel="noreferrer"
      className="text-sm text-primary underline-offset-4 hover:underline"
    >
      Checklist for the opening day
    </a>
  );
}

/** Opens and closes payment for the whole platform. */
export function PaymentCard() {
  const queryClient = useQueryClient();
  const { data, error } = useQuery({ queryKey: QUERY, queryFn: getPayment });
  const change = useMutation({
    mutationFn: setPayment,
    onSuccess: (state) => {
      capture("admin_payment_changed", { open: state.open, trials: state.trials });
      queryClient.setQueryData(QUERY, state);
      void queryClient.invalidateQueries({ queryKey: ["admin", "workspaces"] });
    },
  });

  if (!data) {
    return error ? (
      <ErrorNotice
        error={error}
        title={t("Could not read whether payment is open")}
        variant="panel"
      />
    ) : (
      <Card>
        <CardHeader>
          <CardTitle>Payment</CardTitle>
        </CardHeader>
        <CardContent>
          <FieldsShape rows={1} />
        </CardContent>
      </Card>
    );
  }
  return (
    <PaymentSwitch
      state={data}
      pending={change.isPending}
      error={change.error}
      onChange={(open, done) => change.mutate(open, { onSuccess: done })}
    />
  );
}

export interface PaymentSwitchProps {
  state: PaymentState;
  pending?: boolean;
  error?: Error | null;
  /** Opens or closes payment, and calls done when that is stored. */
  onChange: (open: boolean, done: () => void) => void;
}

export function PaymentSwitch({ state, pending = false, error, onChange }: PaymentSwitchProps) {
  const [asking, setAsking] = useState(false);
  const { open, trials, trial_days: days } = state;
  const blocked = !open && Boolean(state.not_ready);

  return (
    <Card>
      <CardHeader>
        <CardTitle>Payment</CardTitle>
        <CardDescription>
          While payment is closed, nobody can subscribe and a trial has no end. When you open it,
          each trial gets {days} days from that moment. After its trial, a workspace is read-only
          until the owner subscribes. A new workspace then starts its trial with a card.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={open ? "default" : "secondary"}>{open ? t("Open") : t("Closed")}</Badge>
          {state.test_mode && <Badge variant="outline">Stripe test mode</Badge>}
          {open && state.opened_at && (
            <span className="text-sm text-muted-foreground">
              since {new Date(state.opened_at).toLocaleString()}
            </span>
          )}
        </div>
        {state.not_ready && (
          <p className="text-sm text-muted-foreground">Not ready: {state.not_ready}.</p>
        )}
      </CardContent>
      <CardFooter className="justify-between gap-3">
        <ChecklistLink />
        <Button
          variant={open ? "outline" : "default"}
          onClick={() => setAsking(true)}
          disabled={blocked}
        >
          {open ? t("Close payment") : t("Open payment")}
        </Button>
      </CardFooter>

      <Dialog open={asking} onOpenChange={setAsking}>
        <DialogContent className="sm:max-w-[480px]">
          <DialogHeader>
            <DialogTitle>{open ? t("Close payment?") : t("Open payment?")}</DialogTitle>
            <DialogDescription>
              {open
                ? t(
                    "Nobody can subscribe until you open it again. Read-only workspaces open, and trials have no end. Subscriptions stay as they are.",
                  )
                : t(
                    "Owners can subscribe from now on. A workspace without a subscription is read-only after its trial.",
                  )}
            </DialogDescription>
          </DialogHeader>
          <dl className="grid grid-cols-[1fr_auto] gap-x-6 gap-y-2 py-2 text-sm">
            <dt className="text-muted-foreground">Workspaces without a subscription</dt>
            <dd className="text-right font-medium tabular-nums">{trials}</dd>
            {!open && (
              <>
                <dt className="text-muted-foreground">Days that each one gets</dt>
                <dd className="text-right font-medium tabular-nums">{days}</dd>
              </>
            )}
          </dl>
          {!open && state.test_mode && (
            <p className="text-sm text-warning-ink">
              The Stripe key is in test mode. No payment is real.
            </p>
          )}
          {error && <p className="text-sm text-destructive">{error.message}</p>}
          <DialogFooter>
            <Button variant="outline" onClick={() => setAsking(false)}>
              Cancel
            </Button>
            <Button onClick={() => onChange(!open, () => setAsking(false))} disabled={pending}>
              {open ? t("Close payment") : t("Open payment")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  );
}
