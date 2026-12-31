import { useEffect, useId, useRef } from "react";
import { X } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, Card, CardContent } from "@neokapi/ui-primitives";
import { PaymentSteps, usePayment, type PaymentCalls, type PaymentFormProps } from "./PaymentSteps";

export interface CardPanelProps extends PaymentCalls {
  /** When the new card pays for the first time. */
  summary: string;
  publishableKey: string;
  onClose: () => void;
  /** The form in place of Stripe's, for a story or a test. */
  Form?: React.ComponentType<PaymentFormProps>;
}

/**
 * The form for a new card, inside the Billing page. The focus moves into the panel when
 * it opens; the caller moves it back when the panel closes. It is a part of the page and
 * not a dialog, because the confirmation of a bank opens above the page, where a dialog
 * would keep the focus away from it.
 */
export function CardPanel({ summary, publishableKey, onClose, Form, ...calls }: CardPanelProps) {
  const headingId = useId();
  const panel = useRef<HTMLElement>(null);
  const payment = usePayment(true, calls);

  useEffect(() => {
    panel.current?.focus();
    panel.current?.scrollIntoView?.({ block: "nearest" });
  }, []);

  return (
    <section
      ref={panel}
      tabIndex={-1}
      aria-labelledby={headingId}
      data-testid="card-panel"
      className="rounded-xl outline-none focus-visible:ring-2 focus-visible:ring-ring"
      onKeyDown={(e) => {
        if (e.key === "Escape" && !payment.busy) onClose();
      }}
    >
      <Card>
        <CardContent className="space-y-4">
          <div className="flex items-start justify-between gap-4">
            <div>
              <h2 id={headingId} className="text-sm font-medium">
                {t("New card")}
              </h2>
              <p className="text-[11px] text-muted-foreground">{summary}</p>
            </div>
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("Close")}
              disabled={payment.busy}
              onClick={onClose}
            >
              <X aria-hidden />
            </Button>
          </div>
          <PaymentSteps
            payment={payment}
            publishableKey={publishableKey}
            unfinished={t("Your new card is not in use yet")}
            Form={Form}
          />
        </CardContent>
      </Card>
    </section>
  );
}
