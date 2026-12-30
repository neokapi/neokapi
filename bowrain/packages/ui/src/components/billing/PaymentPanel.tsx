import { lazy, Suspense, useCallback, useEffect, useId, useRef, useState } from "react";
import { X } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { PaymentForm, PaymentOutcome } from "@neokapi/bowrain-client";
import { Button, Card, CardContent, Skeleton } from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { SellerNote } from "./SellerNote";
import { StartNow } from "./StartNow";

/** What a payment form needs, and what it reports. */
export interface PaymentFormProps {
  publishableKey: string;
  clientSecret: string;
  /** The form is on the page. */
  onReady: () => void;
  /** The person has paid, or has entered the card. */
  onPaid: () => void;
  onLoadFailed: (error: unknown) => void;
}

const StripePaymentForm = lazy(() => import("./StripePaymentForm"));

export interface PaymentPanelProps {
  title: string;
  /** One line about what the person pays for, such as "Team, 3 seats · $60 a month". */
  summary?: string;
  /** False for a form that stores a card and takes no money. */
  pays?: boolean;
  publishableKey: string;
  /**
   * Opens the form. For a purchase, that is after the person has asked for an immediate
   * start.
   */
  open: () => Promise<PaymentForm>;
  /** Applies the completed form to the workspace. */
  finish: (id: string) => Promise<PaymentOutcome>;
  onFinished: (outcome: PaymentOutcome) => void;
  /** Returns true when the page shows the failure and has closed the panel. */
  onFailed?: (error: unknown) => boolean;
  onClose: () => void;
  /** The form in place of Stripe's, for a story or a test. */
  Form?: React.ComponentType<PaymentFormProps>;
}

type Step =
  | { step: "opening" }
  | { step: "form"; form: PaymentForm; ready: boolean }
  | { step: "failed"; error: unknown }
  | { step: "finishing"; form: PaymentForm }
  | { step: "unfinished"; form: PaymentForm; error: unknown };

/**
 * The payment form inside the page. The focus moves into the panel when it
 * opens; the caller moves it back when the panel closes. It is a part of the
 * page and not a dialog, because the confirmation of a bank opens above the
 * page, where a dialog would keep the focus away from it.
 *
 * A panel that is closed during a payment does not stop it. The server then
 * applies the payment from Stripe's event.
 */
export function PaymentPanel({
  title,
  summary,
  pays = true,
  publishableKey,
  open,
  finish,
  onFinished,
  onFailed,
  onClose,
  Form = StripePaymentForm,
}: PaymentPanelProps) {
  const headingId = useId();
  const panel = useRef<HTMLElement>(null);
  const [state, setState] = useState<Step>({ step: "opening" });
  const [attempt, setAttempt] = useState(0);
  const [startNow, setStartNow] = useState(false);
  const opens = !pays || startNow;

  // The newest callbacks, so that a new render of the page opens no second form.
  const calls = useRef({ open, finish, onFinished, onFailed });
  calls.current = { open, finish, onFinished, onFailed };

  useEffect(() => {
    panel.current?.focus();
    panel.current?.scrollIntoView?.({ block: "nearest" });
  }, []);

  useEffect(() => {
    if (!opens) return;
    let current = true;
    setState({ step: "opening" });
    calls.current.open().then(
      (form) => current && setState({ step: "form", form, ready: false }),
      (error: unknown) => current && setState({ step: "failed", error }),
    );
    return () => {
      current = false;
    };
  }, [attempt, opens]);

  const complete = useCallback((form: PaymentForm) => {
    setState({ step: "finishing", form });
    calls.current.finish(form.id).then(
      (outcome) => calls.current.onFinished(outcome),
      (error: unknown) => {
        if (!calls.current.onFailed?.(error)) setState({ step: "unfinished", form, error });
      },
    );
  }, []);

  const failed = useCallback((error: unknown) => setState({ step: "failed", error }), []);
  const ready = useCallback(
    () => setState((s) => (s.step === "form" && !s.ready ? { ...s, ready: true } : s)),
    [],
  );
  const busy = state.step === "finishing";
  const paid = busy || state.step === "unfinished";

  return (
    <section
      ref={panel}
      tabIndex={-1}
      aria-labelledby={headingId}
      aria-busy={(opens && state.step === "opening") || busy}
      data-testid="payment-panel"
      className="rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-ring"
      onKeyDown={(e) => {
        if (e.key === "Escape" && !busy) onClose();
      }}
    >
      <Card>
        <CardContent className="space-y-4">
          <div className="flex items-start justify-between gap-4">
            <div>
              <h2 id={headingId} className="text-sm font-medium">
                {title}
              </h2>
              {summary && <p className="text-[11px] text-muted-foreground">{summary}</p>}
              {pays && (
                <>
                  <SellerNote />
                  <p className="text-[11px] text-muted-foreground">
                    {t("Stripe's form can show the price in your currency.")}
                  </p>
                </>
              )}
            </div>
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("Close")}
              disabled={busy}
              onClick={onClose}
            >
              <X aria-hidden />
            </Button>
          </div>

          {pays && !paid && (
            <div className="space-y-1">
              <StartNow checked={startNow} onChange={setStartNow} />
              {!startNow && (
                <p className="pl-6.5 text-[11px] text-muted-foreground">
                  {t("The payment form opens after that.")}
                </p>
              )}
            </div>
          )}
          {opens && state.step === "failed" && (
            <ErrorNotice
              error={state.error}
              title={t("The payment form did not open")}
              onRetry={() => setAttempt((n) => n + 1)}
            />
          )}
          {state.step === "unfinished" && (
            <ErrorNotice
              error={state.error}
              title={
                pays
                  ? t("Your purchase is complete, and the page could not be updated")
                  : t("Your new card is not in use yet")
              }
              onRetry={() => complete(state.form)}
            />
          )}
          {state.step === "finishing" && (
            <p role="status" className="text-sm text-muted-foreground">
              {t("Saving…")}
            </p>
          )}
          {opens && (state.step === "opening" || (state.step === "form" && !state.ready)) && (
            <div className="space-y-3" data-testid="payment-loading">
              <span role="status" className="sr-only">
                {t("The payment form is loading")}
              </span>
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-1/2" />
            </div>
          )}
          {opens && state.step === "form" && (
            <Suspense>
              <Form
                publishableKey={publishableKey}
                clientSecret={state.form.clientSecret}
                onReady={ready}
                onPaid={() => complete(state.form)}
                onLoadFailed={failed}
              />
            </Suspense>
          )}
        </CardContent>
      </Card>
    </section>
  );
}
