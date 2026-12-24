import { useState, useEffect, useMemo } from "react";
import { EditionEditor, sourceRuns } from "@neokapi/editor";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
  Button,
  Label,
  Textarea,
  LocaleLabel,
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@neokapi/ui-primitives";
import { useCreateSourceProposal } from "../../hooks/useSourceProposalsApi";
import { ErrorNotice } from "../../errors";
import { AlertTriangle } from "../icons";
import type { BlockInfo, SourceProposalKind } from "../../types/api";
import { sourceEdition } from "../blockAdapter";

/** The kinds of source change a reviewer can propose, in the UI language. */
function kindOptions(): { value: SourceProposalKind; label: string; hint: string }[] {
  return [
    {
      value: "text-fix",
      label: t("Fix the source text"),
      hint: t(
        "A typo or wording fix. The new source replaces the old one and every locale is re-drafted from it.",
      ),
    },
    {
      value: "mark-dnt",
      label: t("Mark do-not-translate"),
      hint: t(
        "This string should not be translated. The new source is applied and recorded do-not-translate.",
      ),
    },
  ];
}

/** How far an approved source change reaches, as one sentence. */
function impactText(localeCount: number | undefined): string {
  if (localeCount && localeCount > 0) {
    return t(
      "{count, plural, one {On approval this re-drafts the # locale, wider than a term mark, which only re-checks the locales that use the term.} other {On approval this re-drafts all # locales, wider than a term mark, which only re-checks the locales that use the term.}}",
      { count: localeCount },
    );
  }
  return t(
    "On approval this re-drafts every locale, wider than a term mark, which only re-checks the locales that use the term.",
  );
}

export interface ProposeSourceChangeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  /** The block whose source the change is for. The editor opens on that source. */
  block: BlockInfo;
  itemName: string;
  sourceLocale: string;
  /** The target locale the reviewer was working on (attribution). */
  foundInLocale?: string;
  /** How many target locales a source change re-drafts (blast-radius legibility). */
  localeCount?: number;
  /** Called with a status message on success. */
  onDone?: (message: string) => void;
}

/**
 * ProposeSourceChangeDialog is the back-to-source lane (RV-F). A reviewer who
 * catches a source-TEXT problem while reviewing a target proposes a fix here.
 * Unlike "Mark as term" (annotate → re-check the locales that use the term), a
 * source change is a TRANSFORM: once a source owner approves it, the source is
 * rewritten and EVERY locale is re-drafted. The dialog makes that wider blast
 * radius legible so a reviewer knows the difference before proposing.
 */
export function ProposeSourceChangeDialog({
  open,
  onOpenChange,
  projectId,
  block,
  itemName,
  sourceLocale,
  foundInLocale,
  localeCount,
  onDone,
}: ProposeSourceChangeDialogProps) {
  const createProposal = useCreateSourceProposal(projectId);
  const source = useMemo(() => sourceEdition(sourceRuns(block)), [block]);
  // The wording with each inline code as its marker, so an approval keeps them.
  const [proposed, setProposed] = useState(source.text);
  const [rationale, setRationale] = useState("");
  const [kind, setKind] = useState<SourceProposalKind>("text-fix");

  useEffect(() => {
    if (open) {
      setProposed(source.text);
      setRationale("");
      setKind("text-fix");
      createProposal.reset();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, source]);

  const options = kindOptions();
  const opt = options.find((o) => o.value === kind)!;
  const trimmed = proposed.trim();
  const unchanged = trimmed === source.text.trim();
  const canSubmit =
    trimmed.length > 0 && !(kind === "text-fix" && unchanged) && !createProposal.isPending;

  const submit = () => {
    createProposal.mutate(
      {
        block_id: block.id,
        item_name: itemName,
        proposed_source: trimmed,
        kind,
        rationale: rationale.trim() || undefined,
        found_in_locale: foundInLocale,
      },
      {
        onSuccess: () => {
          onDone?.("Source change proposed. A source owner will review it.");
          onOpenChange(false);
        },
      },
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent data-testid="propose-source-dialog">
        <DialogHeader>
          <DialogTitle>Propose a source change</DialogTitle>
          <DialogDescription>
            Caught a problem in the source while reviewing{" "}
            {foundInLocale ? <LocaleLabel locale={foundInLocale} hideCode /> : "a translation"}?
            Propose a fix. A source owner approves it, and because that changes the source itself it
            is governed separately from your target review.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-3">
          <div className="space-y-1.5">
            <Label htmlFor="propose-source-kind">Kind</Label>
            <Select value={kind} onValueChange={(v) => setKind(v as SourceProposalKind)}>
              <SelectTrigger id="propose-source-kind" data-testid="propose-source-kind">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {options.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="space-y-1.5">
            <Label id="propose-source-label" className="flex items-center gap-1.5">
              Proposed source
              <LocaleLabel locale={sourceLocale} source className="font-normal" />
            </Label>
            <div role="group" aria-labelledby="propose-source-label">
              <EditionEditor
                content={source}
                locale={sourceLocale}
                onChange={([edit]) => setProposed(edit?.text ?? source.text)}
                compact
                autoFocus={false}
                data-slot="propose-source-text"
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="propose-source-rationale">Why (optional)</Label>
            <Textarea
              id="propose-source-rationale"
              value={rationale}
              onChange={(e) => setRationale(e.target.value)}
              rows={2}
              placeholder="e.g. British spelling; house style is US English"
              data-testid="propose-source-rationale"
            />
          </div>

          {/* Blast-radius legibility: a source change is wider than a term mark. */}
          <div
            className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/5 p-2 text-xs text-warning-ink"
            data-testid="propose-source-impact"
          >
            <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            <span>
              {opt.hint} {impactText(localeCount)}
            </span>
          </div>

          {createProposal.error && (
            <ErrorNotice
              error={createProposal.error}
              title="Couldn't propose the change"
              variant="inline"
            />
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button onClick={submit} disabled={!canSubmit} data-testid="propose-source-submit">
            Propose change
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
