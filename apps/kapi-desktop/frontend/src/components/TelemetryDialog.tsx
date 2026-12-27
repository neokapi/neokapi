import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { DOCS_SITE } from "../guide/topics";
import { api } from "../hooks/useApi";
import { useError } from "./ErrorBanner";

/**
 * The question whether kapi may send usage data. The answer counts for the kapi
 * command line too, which shows the same question (cli/telemetry_ask.go). Both
 * buttons have the same weight, and neither has the focus, so Enter chooses
 * nothing. Closing the dialog leaves the question open.
 */
export function TelemetryDialog({ onClose }: { onClose: () => void }) {
  const { showError } = useError();
  const answer = (yes: boolean) => {
    onClose();
    api.setTelemetryEnabled(yes).catch((err: unknown) => {
      showError(t("Your answer could not be saved"), err);
    });
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent
        className="sm:max-w-[480px]"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          (event.currentTarget as HTMLElement).focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("Help improve kapi?", "Telemetry")}</DialogTitle>
          <DialogDescription>
            {t(
              "kapi can send which screens, commands and formats you use. It never sends your texts, file names or project names. This shows us what to improve and what to remove. You can change this in the settings at any time.",
              "Telemetry",
            )}
          </DialogDescription>
          <a
            href={`${DOCS_SITE}/reference/telemetry`}
            className="w-fit text-sm underline underline-offset-4"
          >
            {t("See everything that kapi sends", "Telemetry")}
          </a>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={() => answer(false)}>
            {t("No", "Telemetry")}
          </Button>
          <Button variant="outline" onClick={() => answer(true)}>
            {t("Yes, send it", "Telemetry")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
