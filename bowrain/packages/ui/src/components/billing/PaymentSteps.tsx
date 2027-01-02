import { lazy, Suspense, useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { FormLook, PaymentForm, PaymentOutcome } from "@neokapi/bowrain-client";
import { Skeleton } from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { formLook } from "./formLook";

/** What a payment form needs, and what it reports. */
export interface PaymentFormProps {
  publishableKey: string;
  clientSecret: string;
  /** The form is on the page. */
  onReady: () => void;
  /** Whether the form waits for Stripe or for a bank, and has to stay open. */
  onBusy?: (busy: boolean) => void;
  /** The person has paid, or has entered the card. */
  onPaid: () => void;
  onLoadFailed: (error: unknown) => void;
}

const StripePaymentForm = lazy(() => import("./StripePaymentForm"));

type Step =
  | { step: "opening" }
  | { step: "form"; form: PaymentForm; ready: boolean; busy: boolean }
  | { step: "failed"; error: unknown }
  | { step: "finishing"; form: PaymentForm }
  | { step: "unfinished"; form: PaymentForm; error: unknown };

export interface PaymentCalls {
  open: (look: FormLook) => Promise<PaymentForm>;
  /** Applies the completed form to the workspace. */
  finish: (id: string) => Promise<PaymentOutcome>;
  onFinished: (outcome: PaymentOutcome) => void;
  /** Returns true when the page shows the failure and has closed the form. */
  onFailed?: (error: unknown) => boolean;
}

export interface Payment {
  /** Whether the form is open, or was completed. */
  wanted: boolean;
  /** The form waits for Stripe or a bank, or is on its way to the server. */
  busy: boolean;
  /** The person has completed the form. */
  paid: boolean;
  state: Step;
  /** The element around the form. Its color goes to Stripe. */
  place: RefObject<HTMLDivElement | null>;
  again: () => void;
  complete: (form: PaymentForm) => void;
  ready: () => void;
  waits: (busy: boolean) => void;
  failed: (error: unknown) => void;
}

/**
 * Opens a payment form while `wanted`, and applies it to the workspace when the person
 * has completed it.
 *
 * A page that is closed during a payment does not stop it. The server then applies the
 * payment from Stripe's event.
 */
export function usePayment(wanted: boolean, calls: PaymentCalls): Payment {
  const [state, setState] = useState<Step>({ step: "opening" });
  const [attempt, setAttempt] = useState(0);
  const place = useRef<HTMLDivElement>(null);

  // The newest callbacks, so that a new render of the page opens no second form.
  const latest = useRef(calls);
  latest.current = calls;

  useEffect(() => {
    if (!wanted) return;
    let current = true;
    setState({ step: "opening" });
    latest.current.open(formLook(place.current)).then(
      (form) => current && setState({ step: "form", form, ready: false, busy: false }),
      (error: unknown) => current && setState({ step: "failed", error }),
    );
    return () => {
      current = false;
    };
  }, [attempt, wanted]);

  const complete = useCallback((form: PaymentForm) => {
    setState({ step: "finishing", form });
    latest.current.finish(form.id).then(
      (outcome) => latest.current.onFinished(outcome),
      (error: unknown) => {
        if (!latest.current.onFailed?.(error)) setState({ step: "unfinished", form, error });
      },
    );
  }, []);
  const failed = useCallback((error: unknown) => setState({ step: "failed", error }), []);
  const ready = useCallback(
    () => setState((s) => (s.step === "form" && !s.ready ? { ...s, ready: true } : s)),
    [],
  );
  const waits = useCallback(
    (busy: boolean) => setState((s) => (s.step === "form" ? { ...s, busy } : s)),
    [],
  );
  const again = useCallback(() => setAttempt((n) => n + 1), []);
  const busy = state.step === "finishing" || (state.step === "form" && state.busy);
  const paid = state.step === "finishing" || state.step === "unfinished";
  return { wanted, busy, paid, state, place, again, complete, ready, waits, failed };
}

/** The form of a payment, and in its place what happens before and after it. */
export function PaymentSteps({
  payment,
  publishableKey,
  unfinished,
  Form = StripePaymentForm,
}: {
  payment: Payment;
  publishableKey: string;
  /** The title when the form is complete and the server could not apply it. */
  unfinished: string;
  /** The form in place of Stripe's, for a story or a test. */
  Form?: React.ComponentType<PaymentFormProps>;
}) {
  const { state, wanted } = payment;
  const loading = state.step === "opening" || (state.step === "form" && !state.ready);
  return (
    <div ref={payment.place} aria-busy={wanted && (state.step === "opening" || payment.busy)}>
      {wanted && state.step === "failed" && (
        <ErrorNotice
          error={state.error}
          title={t("The payment form did not open")}
          onRetry={payment.again}
        />
      )}
      {state.step === "unfinished" && (
        <ErrorNotice
          error={state.error}
          title={unfinished}
          onRetry={() => payment.complete(state.form)}
        />
      )}
      {state.step === "finishing" && (
        <p role="status" className="text-sm text-muted-foreground">
          {t("Saving…")}
        </p>
      )}
      {wanted && loading && (
        <div className="space-y-3" data-testid="payment-loading">
          <span role="status" className="sr-only">
            {t("The payment form is loading")}
          </span>
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-10 w-1/2" />
        </div>
      )}
      {wanted && state.step === "form" && (
        <Suspense>
          <Form
            publishableKey={publishableKey}
            clientSecret={state.form.clientSecret}
            onReady={payment.ready}
            onBusy={payment.waits}
            onPaid={() => payment.complete(state.form)}
            onLoadFailed={payment.failed}
          />
        </Suspense>
      )}
    </div>
  );
}
