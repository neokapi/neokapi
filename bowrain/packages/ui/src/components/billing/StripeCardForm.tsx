import { useEffect, useRef, useState } from "react";
import { Loader2 } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";
import { cardAppearance, cardLook, onThemeChange } from "./cardLook";
import type { PaymentFormProps } from "./PaymentSteps";
import { mountCardFields, type CardFields } from "./stripe";

/**
 * The form for a new card: Stripe's fields in the colors of the page, and a button of our
 * own. Each field is a frame of Stripe, so the card goes from the browser to Stripe.
 *
 * A rejected card stays in the fields, and the same form takes the next one.
 */
export default function StripeCardForm({
  publishableKey,
  clientSecret,
  onReady,
  onBusy,
  onPaid,
  onLoadFailed,
}: PaymentFormProps) {
  const place = useRef<HTMLDivElement>(null);
  const fields = useRef<CardFields>(null);
  const [step, setStep] = useState<"loading" | "open" | "saving">("loading");
  const [rejected, setRejected] = useState<string>();
  const on = useRef({ onReady, onLoadFailed });
  on.current = { onReady, onLoadFailed };

  useEffect(() => {
    const el = place.current;
    if (!el) return;
    const shown = mountCardFields(el, publishableKey, clientSecret, cardLook(el), {
      onReady: () => {
        setStep("open");
        on.current.onReady();
      },
      onLoadFailed: (error) => on.current.onLoadFailed(error),
    });
    fields.current = shown;
    const stop = onThemeChange(() => shown.restyle(cardAppearance(el)));
    return () => {
      stop();
      shown.remove();
    };
  }, [publishableKey, clientSecret]);

  const save = async () => {
    if (!fields.current || step !== "open") return;
    setStep("saving");
    setRejected(undefined);
    onBusy?.(true);
    let reason: string | undefined;
    try {
      reason = await fields.current.save();
    } catch (error) {
      reason = error instanceof Error ? error.message : String(error);
    }
    onBusy?.(false);
    setStep("open");
    if (reason === undefined) onPaid();
    else setRejected(reason || t("The card was not saved"));
  };

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <div ref={place} />
      {step !== "loading" && (
        <div className="mt-4 flex flex-wrap items-center justify-end gap-x-4 gap-y-2">
          {rejected && (
            <p role="alert" className="min-w-0 flex-1 basis-48 text-sm text-destructive">
              {rejected}
            </p>
          )}
          {/* A disabled button loses the focus. This one keeps it, and save ignores it. */}
          <Button
            type="submit"
            className="aria-disabled:cursor-default aria-disabled:opacity-50"
            aria-disabled={step === "saving"}
            aria-busy={step === "saving"}
          >
            {step === "saving" && <Loader2 aria-hidden className="animate-spin" />}
            {t("Save card")}
          </Button>
        </div>
      )}
    </form>
  );
}
