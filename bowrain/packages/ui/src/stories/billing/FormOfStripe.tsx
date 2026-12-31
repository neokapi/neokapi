import { useEffect } from "react";
import { Button, Input } from "@neokapi/ui-primitives";
import type { PaymentFormProps } from "../../components/billing/PaymentSteps";

/** The form in place of Stripe's, which a story cannot load. */
export function FormOfStripe({ onReady, onPaid }: PaymentFormProps) {
  useEffect(onReady, [onReady]);
  return (
    <form
      className="grid gap-3 rounded-lg bg-white p-4 text-black"
      onSubmit={(e) => {
        e.preventDefault();
        onPaid();
      }}
    >
      <Input aria-label="Billing address" placeholder="Address" />
      <Input aria-label="Card number" placeholder="1234 1234 1234 1234" />
      <div className="grid grid-cols-2 gap-3">
        <Input aria-label="Expiry" placeholder="MM / YY" />
        <Input aria-label="Security code" placeholder="CVC" />
      </div>
      <Button type="submit">Pay</Button>
    </form>
  );
}
