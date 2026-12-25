// Approves the translations of the list that pass every check, after the
// person has seen how many they are.

import { useRef, useState } from "react";
import { CheckCheck, Loader2 } from "lucide-react";
import {
  changeSet,
  decideOp,
  originalMoved,
  readBlock,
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
import { api } from "../../hooks/useApi";
import { originalIn, stillListed } from "../../lib/reviewQueue";
import type { ReviewItem, ReviewUnitDetail } from "../../types/api";
import { useError } from "../ErrorBanner";

export interface ApprovePassingProps {
  tabID: string;
  /** The translations of the list that pass every check, in its order. */
  passing: readonly ReviewItem[];
  /** How many of the list stay in it. */
  staying: number;
  changes: ChangePort;
  loadUnit?: (item: ReviewItem) => Promise<ReviewUnitDetail | null>;
  /** Asks before words are lost that a person typed into one of them. */
  leave: (go: () => void) => void;
  onApproved: (item: ReviewItem) => void;
  /** A translation reads differently from its row, or now has findings. */
  onChanged: (item: ReviewItem, to: Partial<ReviewItem>) => void;
}

export function ApprovePassing({
  tabID,
  passing,
  staying,
  changes,
  loadUnit,
  leave,
  onApproved,
  onChanged,
}: ApprovePassingProps) {
  const { showError } = useError();
  // What the person was shown when they opened the question.
  const [asked, setAsked] = useState<{ items: readonly ReviewItem[]; staying: number }>();
  const [done, setDone] = useState<number>();
  const running = done !== undefined;
  const stopped = useRef(false);

  // Each translation is read as it is approved, so the approval binds to the
  // text in the file at that moment and to the original beside it, and its
  // checks run again over that text. One that reads differently from its row,
  // whose original does, or that now has a finding, ends the batch: nothing is
  // approved that the person has not seen.
  const approve = async (items: readonly ReviewItem[]) => {
    const load =
      loadUnit ?? ((it: ReviewItem) => api.getReviewUnit(tabID, it.locale, it.file, it.key));
    const stop = (item: ReviewItem, why: string) =>
      showError(t("The approvals stopped at {key}", { key: item.key }), new Error(why));
    setDone(0);
    stopped.current = false;
    try {
      for (const [i, item] of items.entries()) {
        if (stopped.current) break;
        const [read, unit] = [await readBlock(changes, item.file, item.key), await load(item)];
        if (!read || !unit) break;
        const found = unit.findings.length > 0;
        if (found || !stillListed(unit.target, item.target)) {
          onChanged(item, { target: unit.target, has_findings: found });
          stop(
            item,
            found
              ? t("The block now trips a check. Review it before approving it.")
              : t("The block changed since the queue listed it. Review the text as it stands."),
          );
          break;
        }
        const originalChanged = () => {
          onChanged(item, { source: unit.source });
          stop(
            item,
            t(
              "The original changed since the queue listed it. Read the translation against the new one.",
            ),
          );
        };
        if (!stillListed(unit.source, item.source)) {
          originalChanged();
          break;
        }
        const original = originalIn(read, unit.source_locale ?? item.source_locale ?? "");
        const res = await changes.apply(
          changeSet([decideOp(read.ref, { rev: read.rev, basis: original?.rev }, "establish")]),
        );
        if (!res) break;
        if (res.status !== "applied") {
          const stale = staleRefusal(res);
          if (stale && originalMoved(stale.op)) originalChanged();
          else stop(item, refusalMessage(res));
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
        onClick={() => leave(() => setAsked({ items: passing, staying }))}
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
