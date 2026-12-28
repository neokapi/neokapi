// The languages a person reviews in a project. Review shows what waits in
// them, and the list of documents shows them first. The choice is the
// person's own and is the same on the phone.

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Checkbox,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  EmptyState,
  ErrorNotice,
  LocaleLabel,
  RowsShape,
} from "@neokapi/ui-primitives";
import { useApi } from "../../context/ApiContext";

export interface ReviewLanguagesDialogProps {
  workspaceSlug: string;
  projectId: string;
  open: boolean;
  onClose: () => void;
  /** The choice was saved. */
  onSaved?: () => void;
}

export function ReviewLanguagesDialog({
  workspaceSlug: ws,
  projectId,
  open,
  onClose,
  onSaved,
}: ReviewLanguagesDialogProps) {
  const api = useApi();
  const qc = useQueryClient();
  const queryKey = ["review-languages", ws, projectId];
  const languages = useQuery({
    queryKey,
    queryFn: () => api.getReviewLanguages(ws, projectId),
    enabled: open,
  });
  // What the person has ticked, once they have changed something.
  const [picked, setPicked] = useState<string[]>();
  const close = () => {
    setPicked(undefined);
    onClose();
  };
  const save = useMutation({
    mutationFn: (followed: string[]) => api.setReviewLanguages(ws, projectId, followed),
    onSuccess: (next) => {
      qc.setQueryData(queryKey, next);
      onSaved?.();
      close();
    },
  });

  const allowed = languages.data?.allowed ?? [];
  const followed = picked ?? languages.data?.followed ?? [];
  return (
    <Dialog open={open} onOpenChange={(to) => !to && close()}>
      <DialogContent className="sm:max-w-md" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t("Languages you review")}</DialogTitle>
        </DialogHeader>
        {languages.isError ? (
          <ErrorNotice error={languages.error} title={t("The languages could not be read")} />
        ) : !languages.data ? (
          <RowsShape rows={4} mark="icon" className="-mx-2" rowClassName="px-2" />
        ) : allowed.length === 0 ? (
          <EmptyState title={t("You can’t review translations here.")} />
        ) : (
          <ul className="-mx-2 max-h-[50vh] overflow-y-auto" data-slot="review-languages">
            {allowed.map((locale) => (
              <li key={locale}>
                <label className="flex cursor-pointer items-center gap-3 rounded-md px-2 py-2 text-sm hover:bg-muted">
                  <Checkbox
                    checked={followed.includes(locale)}
                    onCheckedChange={(on) =>
                      setPicked(allowed.filter((l) => (l === locale ? on : followed.includes(l))))
                    }
                  />
                  <LocaleLabel locale={locale} />
                </label>
              </li>
            ))}
          </ul>
        )}
        {save.isError && <ErrorNotice error={save.error} title={t("That was not saved")} />}
        <DialogFooter>
          <Button variant="outline" onClick={close}>
            {t("Cancel")}
          </Button>
          <Button
            disabled={!picked || save.isPending}
            onClick={() => picked && save.mutate(picked)}
          >
            {t("Save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
