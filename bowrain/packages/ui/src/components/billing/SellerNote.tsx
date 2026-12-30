import { t } from "@neokapi/i18n-react/runtime";

/** Who takes the payment, for each place where a person pays. */
export function SellerNote() {
  return (
    <p className="text-[11px] text-muted-foreground" data-testid="seller-note">
      {t(
        "Link, a company of Stripe, takes the payment. It adds the VAT and sends you the receipt, with the name “Sold through Link”.",
      )}
    </p>
  );
}
