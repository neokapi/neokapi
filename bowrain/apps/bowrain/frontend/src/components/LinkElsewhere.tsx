import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives/components/ui/dialog";
import { serverHost } from "@neokapi/bowrain-client";
import type { DeepLink } from "../lib/deepLink";

/**
 * Asks about a link to another server than the one the person is signed in to.
 * The app stays on its own server: the page opens in the browser, or not at all.
 */
export function LinkElsewhere({
  link,
  serverURL,
  onOpen,
  onClose,
}: {
  link: DeepLink;
  serverURL: string;
  onOpen: () => void;
  onClose: () => void;
}) {
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent showCloseButton={false} data-testid="link-elsewhere">
        <DialogHeader>
          <DialogTitle>
            {t("This link opens on {host}", { host: serverHost(link.server_url) })}
          </DialogTitle>
          <DialogDescription>
            {t("You are signed in to {host}. Open the link in your browser only if you trust it.", {
              host: serverHost(serverURL),
            })}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" data-testid="link-elsewhere-cancel" autoFocus onClick={onClose}>
            {t("Cancel")}
          </Button>
          <Button data-testid="link-elsewhere-open" onClick={onOpen} className="sm:ml-4">
            {t("Open in browser")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
