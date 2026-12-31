import { t } from "@neokapi/i18n-react/runtime";
import { Alert, AlertDescription, AlertTitle } from "@neokapi/ui-primitives";

/** The test card of Stripe that every payment accepts. */
const TEST_CARD = "4242 4242 4242 4242";

/** For a workspace that pays in the sandbox of Stripe. */
export function TestModeNotice() {
  return (
    <Alert data-testid="billing-test-mode">
      <AlertTitle>{t("Test mode")}</AlertTitle>
      <AlertDescription>
        {t(
          "This workspace pays with test cards, and no money is taken. Use the card number {card} with any later date and any three digits.",
          { card: TEST_CARD },
        )}
      </AlertDescription>
    </Alert>
  );
}
