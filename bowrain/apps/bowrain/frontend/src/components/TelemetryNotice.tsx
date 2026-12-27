import { useState } from "react";
import { Button } from "@neokapi/ui-primitives/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives/components/ui/dialog";
import {
  analyticsAvailable,
  isNoticeShown,
  markNoticeShown,
  setTelemetryEnabled,
} from "../analytics";

/**
 * One-time first-run notice for the opt-out desktop analytics (decision D1).
 * Shown once per install (persisted with the telemetry setting), only in
 * builds that carry an analytics key and when Do Not Track is unset. The
 * off-switch is inline; the settings page carries the same toggle afterwards.
 */
export function TelemetryNotice() {
  const [open, setOpen] = useState(() => analyticsAvailable() && !isNoticeShown());
  if (!open) return null;

  const close = () => {
    markNoticeShown();
    setOpen(false);
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o) close();
      }}
    >
      <DialogContent className="sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>Usage statistics</DialogTitle>
          <DialogDescription>
            Bowrain sends which pages and functions you use, linked to the number of your account,
            without your name or email address. Your texts, file names and project names are never
            sent. This shows us what to improve and what to remove. You can turn it off now, or at
            any time in Settings.
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            variant="outline"
            onClick={() => {
              setTelemetryEnabled(false);
              close();
            }}
          >
            Disable
          </Button>
          <Button onClick={close}>OK</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
