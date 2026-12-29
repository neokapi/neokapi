import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  ChangeButton,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  LinesShape,
} from "@neokapi/ui-primitives";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ErrorNotice } from "../../errors";
import { useCallerPermissions } from "../../hooks/useCallerPermissions";
import type { ApprovePassingRequest, ApprovePassingResult } from "../../types/api";
import { Fact, Facts } from "./entryDetail";

export interface ApprovePassingProps {
  projectId: string;
  /** The translations the reviewer is looking at. The pass goes no further. */
  scope: Omit<ApprovePassingRequest, "dry_run">;
  onApproved: (result: ApprovePassingResult) => void;
}

/** Why some translations stay, each with how many. */
function reasons(r: ApprovePassingResult): { name: string; count: number }[] {
  return [
    { name: t("Failing a check"), count: r.skipped_failing_checks },
    { name: t("Breaking a term rule"), count: r.skipped_term_violations },
    { name: t("Terms not checked yet"), count: r.skipped_terms_not_checked },
    { name: t("Below the voice score"), count: r.skipped_below_voice_bar },
    { name: t("Voice not checked yet"), count: r.skipped_voice_not_checked ?? 0 },
    { name: t("Original changed since"), count: r.skipped_original_changed ?? 0 },
    { name: t("Written by you"), count: r.skipped_self_authored },
  ].filter((x) => x.count > 0);
}

/**
 * Approves every translation in view that passes the checks. It counts them
 * first, and says why the others stay.
 */
export function ApprovePassing({ projectId, scope, onApproved }: ApprovePassingProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const { can } = useCallerPermissions(projectId);
  const [open, setOpen] = useState(false);
  const preview = useQuery({
    queryKey: ["approve-passing", ws, projectId, scope],
    queryFn: () => api.approvePassingReview(ws, projectId, { ...scope, dry_run: true }),
    enabled: open && !!ws,
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
  const approve = useMutation({
    mutationFn: () => api.approvePassingReview(ws, projectId, scope),
    onSuccess: (res) => {
      setOpen(false);
      onApproved(res);
    },
  });
  const locales = scope.locales ?? [];
  if (locales.length > 0 ? !locales.some((l) => can("review", l)) : !can("review")) return null;

  const found = preview.isFetching ? undefined : preview.data;
  const stay = found ? reasons(found) : [];
  const error = approve.error ?? preview.error;
  return (
    <>
      <ChangeButton
        size="sm"
        variant="outline"
        data-slot="review-approve-passing"
        onClick={() => {
          approve.reset();
          setOpen(true);
        }}
      >
        Approve all that pass
      </ChangeButton>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-md" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {!found
                ? t("Approve all that pass")
                : found.approved > 0
                  ? t(
                      "{count, plural, one {Approve # translation?} other {Approve # translations?}}",
                      { count: found.approved },
                    )
                  : t("No translation passes every check")}
            </DialogTitle>
          </DialogHeader>
          {error ? (
            <ErrorNotice
              error={error}
              title={
                approve.error
                  ? t("The translations were not approved")
                  : t("The translations could not be counted")
              }
              variant="inline"
            />
          ) : !found ? (
            <LinesShape />
          ) : (
            stay.length > 0 && (
              <section aria-labelledby="approve-passing-stay" className="flex flex-col gap-2">
                <h3 id="approve-passing-stay" className="text-sm font-medium">
                  {t("{count, plural, one {# stays in the queue} other {# stay in the queue}}", {
                    count: found.skipped,
                  })}
                </h3>
                <Facts>
                  {stay.map((r) => (
                    <Fact key={r.name} name={r.name}>
                      <span className="tabular-nums">
                        {t("{count, number}", "how many translations", { count: r.count })}
                      </span>
                    </Fact>
                  ))}
                </Facts>
              </section>
            )
          )}
          <DialogFooter>
            <Button variant="ghost" onClick={() => setOpen(false)}>
              {found?.approved === 0 ? t("Close") : t("Cancel")}
            </Button>
            {found?.approved !== 0 && (
              <Button
                variant="success"
                data-slot="review-approve-passing-confirm"
                disabled={!found || approve.isPending}
                onClick={() => approve.mutate()}
              >
                {approve.isPending ? t("Approving…") : t("Approve them")}
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
