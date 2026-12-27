import { useEffect, useRef } from "react";
import type { PaymentFormProps } from "./PaymentPanel";
import { mountPaymentPage } from "./stripe";

/**
 * Stripe's payment page in a frame of checkout.stripe.com. The address, the VAT
 * number and the card go from the browser to Stripe. The page has Stripe's own
 * colours, which are light in both themes.
 */
export default function StripePaymentForm({
  publishableKey,
  clientSecret,
  onReady,
  onPaid,
  onLoadFailed,
}: PaymentFormProps) {
  const place = useRef<HTMLDivElement>(null);
  const on = useRef({ onReady, onPaid, onLoadFailed });
  on.current = { onReady, onPaid, onLoadFailed };

  useEffect(() => {
    if (!place.current) return;
    return mountPaymentPage(place.current, publishableKey, clientSecret, {
      onReady: () => on.current.onReady(),
      onPaid: () => on.current.onPaid(),
      onLoadFailed: (error) => on.current.onLoadFailed(error),
    });
  }, [publishableKey, clientSecret]);

  return <div ref={place} className="overflow-hidden rounded-lg bg-white" />;
}
