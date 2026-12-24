// The prompt an edit raises when the server refuses it as governed: banning or
// promoting a term, un-forbidding one, a do-not-translate flag or a replaced-by
// relation. Sending it for review puts the edit into a change-set, which another
// person decides in Changes.
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives";
import { GitPullRequest } from "../../components/icons";
import { ErrorNotice } from "../../errors";
import { useProposeChange } from "../../hooks/useChangesetsApi";
import type { GovernedEditError } from "./restConceptSource";

export interface GovernedEditDialogProps {
  /** The refusal to explain, or null when the dialog is closed. */
  error: GovernedEditError | null;
  onClose: () => void;
  /** The edit was sent for review: open its change-set. */
  onProposed?: (changesetId: string) => void;
}

export function GovernedEditDialog({ error, onClose, onProposed }: GovernedEditDialogProps) {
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
            It takes effect once a reviewer approves it and it merges.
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
                    onProposed?.(changeset.id);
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
