// The prompt an edit raises when the server refuses it as governed: banning or
// promoting a term, un-forbidding one, a do-not-translate flag or a replaced-by
// relation. Sending it for review puts the edit into a change-set, which another
// person decides in Changes. The owner of a workspace where nobody else may
// approve it decides it by sending it.
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { GitPullRequest } from "../../components/icons";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ErrorNotice } from "../../errors";
import { useProposeChange } from "../../hooks/useChangesetsApi";
import type { GovernedEditError } from "./restConceptSource";

export interface GovernedEditDialogProps {
  /** The refusal to explain, or null when the dialog is closed. */
  error: GovernedEditError | null;
  onClose: () => void;
  /** The edit waits for a review: open its change-set. */
  onProposed?: (changesetId: string) => void;
}

export function GovernedEditDialog({ error, onClose, onProposed }: GovernedEditDialogProps) {
  const { activeWorkspace } = useWorkspace();
  const propose = useProposeChange();
  const proposal = error?.proposal;

  const close = () => {
    propose.reset();
    onClose();
  };

  return (
    <Dialog open={error !== null} onOpenChange={(open) => !open && close()}>
      <DialogContent className="sm:max-w-md" data-slot="concept-governed-dialog">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <GitPullRequest className="size-4 text-primary" />
            This change needs review
          </DialogTitle>
          <DialogDescription>
            {activeWorkspace?.role === "owner"
              ? t(
                  "It takes effect once another member approves it, or at once if nobody else here can.",
                )
              : t("It takes effect once a reviewer approves it and it merges.")}
          </DialogDescription>
        </DialogHeader>
        {proposal && (
          <p className="rounded-md border bg-muted/20 px-3 py-2 text-sm" translate="no">
            {proposal.name}
          </p>
        )}
        {propose.error ? (
          <ErrorNotice
            variant="inline"
            error={propose.error}
            title="The change was not sent for review"
          />
        ) : null}
        <DialogFooter>
          <Button variant="ghost" size="sm" onClick={close}>
            Not now
          </Button>
          {proposal && (
            <Button
              size="sm"
              disabled={propose.isPending}
              onClick={() =>
                propose.mutate(proposal, {
                  onSuccess: (changeset) => {
                    close();
                    if (changeset.status !== "merged") onProposed?.(changeset.id);
                  },
                })
              }
            >
              <GitPullRequest />
              Send for review
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
