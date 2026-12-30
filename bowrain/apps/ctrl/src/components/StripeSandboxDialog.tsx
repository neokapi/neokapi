import { useMutation, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  ErrorNotice,
} from "@neokapi/ui";
import { setStripeSandbox } from "../api";
import { capture } from "../analytics";

export interface StripeSandboxDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workspaceId: string;
  /** Whether the workspace pays in the sandbox now. */
  sandbox: boolean;
}

/** Puts a workspace into the Stripe sandbox, or takes it out, after a confirmation. */
export function StripeSandboxDialog({
  open,
  onOpenChange,
  workspaceId,
  sandbox,
}: StripeSandboxDialogProps) {
  const queryClient = useQueryClient();
  const change = useMutation({
    mutationFn: () => setStripeSandbox(workspaceId, !sandbox),
    onSuccess: (state) => {
      capture("admin_stripe_sandbox_changed", {
        workspace_id: workspaceId,
        sandbox: state.sandbox,
      });
      void queryClient.invalidateQueries({ queryKey: ["admin", "workspace", workspaceId] });
      void queryClient.invalidateQueries({ queryKey: ["admin", "workspaces"] });
      onOpenChange(false);
    },
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>{sandbox ? t("End payment test?") : t("Test payment here?")}</DialogTitle>
          <DialogDescription>
            {sandbox
              ? t(
                  "The test subscription ends, and the workspace is in a trial without a card again. Credits that it bought stay.",
                )
              : t(
                  "The workspace starts again as a new one, and is read-only until the owner starts a trial with a test card, also while payment is closed. Credits that the owner buys are real and can be used.",
                )}
          </DialogDescription>
        </DialogHeader>
        {change.error && (
          <ErrorNotice error={change.error} title={t("The workspace did not change")} />
        )}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button onClick={() => change.mutate()} disabled={change.isPending}>
            {sandbox ? t("End payment test") : t("Test payment")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
