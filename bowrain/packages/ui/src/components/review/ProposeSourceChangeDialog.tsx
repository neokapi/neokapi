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
import type { BlockInfo, SourceProposalKind } from "../../types/api";
import { sourceEdition } from "../blockAdapter";

/** The kinds of source change a reviewer can propose, in the UI language. */
function kindOptions(): { value: SourceProposalKind; label: string }[] {
  return [
    { value: "text-fix", label: t("Fix the source text") },
    { value: "mark-dnt", label: t("Mark do-not-translate") },
  ];
}

/** What an approval of the change does to the translations. */
function effectOf(kind: SourceProposalKind, languages = 0): string {
  if (kind === "mark-dnt")
    return t("Once approved, these words stay as they are in every language.");
  return languages > 0
    ? t(
        "{count, plural, one {Once approved, the text is translated again in # language.} other {Once approved, the text is translated again in # languages.}}",
        { count: languages },
      )
    : t("Once approved, the text is translated again in every language.");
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
  /** How many languages the project is translated into. */
  localeCount?: number;
  /** Called with a status message on success. */
  onDone?: (message: string) => void;
}

/**
 * Suggests another wording of a source text to somebody who may edit it, from
 * the translation a reviewer found the fault in. The dialog says what an
 * approval does: every language is translated again.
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
          onDone?.(t("Suggested. It waits for approval."));
          onOpenChange(false);
        },
      },
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent data-testid="propose-source-dialog" data-sensitive="">
        <DialogHeader>
          <DialogTitle>Propose a source change</DialogTitle>
          <DialogDescription>Somebody who may edit the source text approves it.</DialogDescription>
        </DialogHeader>

        <div className="space-y-3">
          <div className="space-y-1.5">
            <Label htmlFor="propose-source-kind">Kind</Label>
            <Select value={kind} onValueChange={(v) => setKind(v as SourceProposalKind)}>
              <SelectTrigger id="propose-source-kind" data-testid="propose-source-kind">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {kindOptions().map((o) => (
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

          <p className="text-xs text-muted-foreground" data-testid="propose-source-impact">
            {effectOf(kind, localeCount)}
          </p>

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
