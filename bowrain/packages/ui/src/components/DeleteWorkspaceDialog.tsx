import { useEffect, useId, useState } from "react";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  RowsShape,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { WorkspaceDeletion } from "../types/api";
import { ErrorNotice } from "../errors";

export interface DeleteWorkspaceDialogProps {
  /** What goes with the workspace. It is undefined while it is read. */
  deletion?: WorkspaceDeletion;
  open: boolean;
  pending: boolean;
  error?: unknown;
  /** Gets the name as the owner typed it. */
  onConfirm: (name: string) => void;
  onClose: () => void;
}

/** What a deleted workspace takes with it. The owner types its name to confirm. */
export function DeleteWorkspaceDialog({
  deletion,
  open,
  pending,
  error,
  onConfirm,
  onClose,
}: DeleteWorkspaceDialogProps) {
  const id = useId();
  const [typed, setTyped] = useState("");
  useEffect(() => {
    if (!open) setTyped("");
  }, [open]);
  const matches = !!deletion && typed.trim() === deletion.name;

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !pending && onClose()}>
      <DialogContent className="sm:max-w-[480px]">
        <form
          className="contents"
          onSubmit={(e) => {
            e.preventDefault();
            if (matches && !pending) onConfirm(typed.trim());
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("Delete the workspace?")}</DialogTitle>
            <DialogDescription>{t("You cannot undo this.")}</DialogDescription>
          </DialogHeader>
          {!deletion && !error && <RowsShape rows={2} />}
          {deletion && (
            <>
              <ul className="divide-y divide-border/50 rounded-md border border-border/50 text-sm">
                <Goes
                  what={t("{count, plural, =0 {Content} one {# project} other {# projects}}", {
                    count: deletion.projects,
                  })}
                  means={t("Deleted, with files, terms, voice and history.")}
                />
                {deletion.other_members > 0 && (
                  <Goes
                    what={t("{count, plural, one {# other member} other {# other members}}", {
                      count: deletion.other_members,
                    })}
                    means={t("They have no access from now on.")}
                  />
                )}
                {deletion.subscribed && <Goes what={t("Subscription")} means={paidMonth()} />}
              </ul>
              <div className="grid gap-2">
                <Label htmlFor={id}>{t("Type {name} to confirm", { name: deletion.name })}</Label>
                <Input
                  id={id}
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                  autoComplete="off"
                  autoFocus
                  disabled={pending}
                />
              </div>
            </>
          )}
          {error != null && (
            <ErrorNotice title={t("Couldn't delete the workspace")} error={error} variant="panel" />
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={pending}>
              {t("Cancel")}
            </Button>
            <Button type="submit" variant="destructive" disabled={!matches || pending}>
              {t("Delete workspace")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** What happens to the month that is paid already. */
const paidMonth = () => t("Ends today. The rest of the month is not paid back.");

function Goes({ what, means }: { what: string; means: string }) {
  return (
    <li className="px-3 py-2">
      <span className="font-medium">{what}</span>
      <span className="block text-xs text-muted-foreground">{means}</span>
    </li>
  );
}
