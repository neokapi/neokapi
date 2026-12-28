// Approves the translations of the list that pass every check, after the
// person has seen how many they are.

import { useRef, useState } from "react";
import { CheckCheck, Loader2 } from "lucide-react";
import {
  changeSet,
  decideOp,
  originalMoved,
  refusalMessage,
  staleRefusal,
  type ChangePort,
} from "@neokapi/editor";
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
import { captureAction } from "../../analytics";
import { api } from "../../hooks/useApi";
import { rowRef } from "../../lib/reviewQueue";
import type { ReviewItem, ReviewUnitDetail } from "../../types/api";
import { useError } from "../ErrorBanner";

export interface ApprovePassingProps {
  tabID: string;
  /** The translations of the list that pass every check, in its order. */
  passing: readonly ReviewItem[];
  /** How many of the list stay in it. */
  staying: number;
  /** How many of those pass, and were made for an earlier original. */
  outdated: number;
  changes: ChangePort;
  loadUnit?: (item: ReviewItem) => Promise<ReviewUnitDetail | null>;
  /** Asks before words are lost that a person typed into one of them. */
  leave: (go: () => void) => void;
  onApproved: (item: ReviewItem) => void;
  /** A translation reads differently from its row, or now has findings. */
  onChanged: (item: ReviewItem, to: Partial<ReviewItem>) => void;
}

/** Why translations that pass are left out: their originals changed. */
const changedSince = (count: number): string =>
  t(
    "{count, plural, one {The original of # translation has changed since. Compare both texts, then approve it on its own.} other {The originals of # translations have changed since. Compare both texts, then approve each on its own.}}",
    { count },
  );

export function ApprovePassing({
  tabID,
  passing,
  staying,
  outdated,
  changes,
  loadUnit,
  leave,
  onApproved,
  onChanged,
}: ApprovePassingProps) {
  const { showError } = useError();
  // What the person was shown when they opened the question.
  const [asked, setAsked] = useState<{
    items: readonly ReviewItem[];
    staying: number;
    outdated: number;
  }>();
  const [done, setDone] = useState<number>();
  const running = done !== undefined;
  const stopped = useRef(false);

  // Each translation is checked again as it is approved. The approval names the
  // revisions its row was listed with, so it is refused when the translation or
  // the original beside it reads differently now. That and a new finding end the
  // batch: nothing is approved but what the list was made from.
  const approve = async (items: readonly ReviewItem[]) => {
    const load =
      loadUnit ?? ((it: ReviewItem) => api.getReviewUnit(tabID, it.locale, it.file, it.key));
    /** Leaves the row in the list, as its text reads now, and says why. */
    const stop = (
      item: ReviewItem,
      unit: ReviewUnitDetail | null,
      why: string,
      now?: Partial<ReviewItem>,
    ) => {
      if (unit) {
        const { source, target, rev, basis, findings } = unit;
        onChanged(item, { source, target, rev, basis, has_findings: findings.length > 0, ...now });
      }
      showError(t("The approvals stopped at {key}", { key: item.key }), new Error(why));
    };
    captureAction("approve_all_passing");
    setDone(0);
    stopped.current = false;
    try {
      for (const [i, item] of items.entries()) {
        if (stopped.current) break;
        const unit = await load(item);
        if (!unit) break;
        if (unit.findings.length > 0) {
          stop(item, unit, t("The block now trips a check. Review it before approving it."));
          break;
        }
        const listed = { rev: item.rev ?? "", basis: item.basis };
        const res = await changes.apply(changeSet([decideOp(rowRef(item), listed, "establish")]));
        if (!res) break;
        if (res.status !== "applied") {
          const stale = staleRefusal(res);
          const moved = !!stale && originalMoved(stale.op);
          stop(
            item,
            stale && (await load(item)),
            !stale
              ? refusalMessage(res)
              : moved
                ? t(
                    "The original changed since the queue listed it. Read the translation against the new one.",
                  )
                : t("The block changed since the queue listed it. Review the current text."),
            moved ? { stale: true } : undefined,
          );
          break;
        }
        onApproved(item);
        setDone(i + 1);
      }
    } catch (err) {
      showError(t("The approvals stopped"), err);
    } finally {
      setDone(undefined);
      setAsked(undefined);
    }
  };

  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={passing.length === 0}
        title={passing.length === 0 && outdated > 0 ? changedSince(outdated) : undefined}
        onClick={() => leave(() => setAsked({ items: passing, staying, outdated }))}
        data-slot="review-approve-passing"
      >
        <CheckCheck />
        {t("Approve all that pass")}
      </Button>
      {asked && (
        <Dialog open onOpenChange={(open) => !open && !running && setAsked(undefined)}>
          <DialogContent showCloseButton={false} data-slot="review-approve-dialog">
            <DialogHeader>
              <DialogTitle>
                {t(
                  "{count, plural, one {Approve # translation?} other {Approve # translations?}}",
                  { count: asked.items.length },
                )}
              </DialogTitle>
              <DialogDescription>
                {t(
                  "{count, plural, =0 {Every translation in this list passes.} one {# stays in the queue.} other {# stay in the queue.}}",
                  { count: asked.staying },
                )}
              </DialogDescription>
              {asked.outdated > 0 && (
                <p className="text-sm text-warning-ink" data-slot="review-approve-outdated">
                  {changedSince(asked.outdated)}
                </p>
              )}
            </DialogHeader>
            <DialogFooter>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  if (running) stopped.current = true;
                  else setAsked(undefined);
                }}
              >
                {running ? t("Stop", "end the approval of many translations") : t("Cancel")}
              </Button>
              <Button
                variant="success"
                size="sm"
                disabled={running}
                onClick={() => void approve(asked.items)}
                data-slot="review-approve-confirm"
              >
                {running && <Loader2 className="animate-spin" />}
                {running
                  ? t("Approving {done} of {total}…", { done, total: asked.items.length })
                  : t("Approve them")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
