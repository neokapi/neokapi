import { t } from "@neokapi/i18n-react/runtime";

/** Who the person buys from, for each place where they pay. */
export function SellerNote() {
  return (
    <p className="text-[11px] text-muted-foreground" data-testid="seller-note">
      {t(
        "You buy from Link, a company of Stripe. Link adds the VAT and sends you the receipt, with the name “Sold through Link”.",
      )}
    </p>
  );
}
