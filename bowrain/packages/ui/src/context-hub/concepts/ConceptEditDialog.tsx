// ConceptEditDialog edits one concept (AD-021): its definition, domain and
// do-not-translate flag, and each term's status. An ordinary change, such as a
// definition or proposed → approved, lands at once. The server refuses a governed
// one (to or from forbidden or preferred, do-not-translate); the dialog then
// closes and the source's onGovernedEdit raises the prompt to send it for review.
import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Textarea,
} from "@neokapi/ui-primitives";
import type { TermStatus } from "@neokapi/concept-ui";
import { TERM_STATUSES, TERM_STATUS_LABEL, useConceptName } from "@neokapi/concept-ui";
import { ErrorNotice } from "../../errors";
import { useAnalytics } from "../../context/AnalyticsContext";
import { AnalyticsEvents } from "../../analytics-events";
import type { ConceptInfo, TermInfo } from "../../types/api";
import {
  conceptFromInfo,
  isGovernedEditError,
  termFromInfo,
  type ConceptDetailsPatch,
  type WorkspaceConceptSource,
} from "./restConceptSource";

export interface ConceptEditDialogProps {
  /** The concept being edited. */
  concept: ConceptInfo;
  /** The governance-aware source the changes are written through. */
  source: WorkspaceConceptSource;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called after a change lands, so the page can read the concept again. */
  onApplied?: () => void;
}

export function ConceptEditDialog({ open, onOpenChange, ...edit }: ConceptEditDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <ConceptEdit {...edit} onClose={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

/**
 * One editing of the concept, from opening the dialog to closing it. Every save
 * starts from the concept as it was opened, or as the save before left it: the
 * page behind reads the concept again at any time, and a save that started from
 * that reading would write over what somebody else changed unseen.
 */
function ConceptEdit({
  concept,
  source,
  onApplied,
  onClose,
}: Pick<ConceptEditDialogProps, "concept" | "source" | "onApplied"> & { onClose: () => void }) {
  const { capture } = useAnalytics();
  const [opened, setOpened] = useState(concept);
  const [waits, setWaits] = useState(false);
  // Named for the message placeholder it fills: the extracted key covers the
  // placeholder name, so renaming this orphans the string's translations.
  const primaryName = useConceptName(conceptFromInfo(opened));

  const saved = (now: ConceptInfo | null) => {
    if (now) setOpened(now);
    setWaits(!now);
    onApplied?.();
  };
  const refused = (error: unknown) => {
    // The source raised the prompt to send it for review: make way for it.
    if (isGovernedEditError(error)) onClose();
    // The concept is another one by now: have it read again for the next opening.
    else onApplied?.();
  };

  const changeStatus = useMutation({
    mutationFn: ({ term, status }: { term: TermInfo; status: TermStatus }) =>
      source.saveTermStatus(opened, term, status),
    onSuccess: (now, { term, status }) => {
      capture(AnalyticsEvents.glossarySaved, { status, locale: term.locale });
      saved(now);
    },
    onError: refused,
  });

  return (
    <>
      <DialogHeader>
        <DialogTitle>Edit “{primaryName}”</DialogTitle>
        <DialogDescription>
          Banning or promoting a term, and changing do-not-translate, needs a review.
        </DialogDescription>
      </DialogHeader>

      <ConceptDetailsForm opened={opened} source={source} onSaved={saved} onRefused={refused} />

      {opened.terms.length === 0 ? (
        <p className="py-4 text-sm text-muted-foreground">This concept has no terms to edit.</p>
      ) : (
        <ul className="space-y-2">
          {opened.terms.map((term) => (
            <li
              key={`${term.locale}:${term.text}`}
              className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2"
            >
              <span className="flex min-w-0 items-center gap-2">
                <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                  {term.locale}
                </Badge>
                <span className="truncate text-sm font-medium text-foreground">{term.text}</span>
              </span>
              <Select
                value={termFromInfo(term).status}
                onValueChange={(value) =>
                  changeStatus.mutate({ term, status: value as TermStatus })
                }
                disabled={changeStatus.isPending}
              >
                <SelectTrigger size="sm" className="w-40" aria-label={`Status for ${term.text}`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TERM_STATUSES.map((status) => (
                    <SelectItem key={status} value={status}>
                      {TERM_STATUS_LABEL[status]}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </li>
          ))}
        </ul>
      )}

      {changeStatus.error && !isGovernedEditError(changeStatus.error) && (
        <ErrorNotice
          title={t("Couldn't change the term status")}
          error={changeStatus.error}
          variant="inline"
        />
      )}

      {waits && (
        <p role="status" className="text-sm text-muted-foreground">
          {t("Suggested. It waits for approval.")}
        </p>
      )}

      <DialogFooter>
        <Button variant="outline" size="sm" onClick={onClose}>
          Done
        </Button>
      </DialogFooter>
    </>
  );
}

/** The concept's own fields. Saving writes what changed. */
function ConceptDetailsForm({
  opened,
  source,
  onSaved,
  onRefused,
}: {
  opened: ConceptInfo;
  source: WorkspaceConceptSource;
  onSaved: (concept: ConceptInfo | null) => void;
  onRefused: (error: unknown) => void;
}) {
  // Only what the person changed: a field they left alone shows what it holds.
  const [edits, setEdits] = useState<ConceptDetailsPatch>({});
  const change = (patch: ConceptDetailsPatch) => setEdits((prev) => ({ ...prev, ...patch }));
  const definition = edits.definition ?? opened.definition;
  const domain = edits.domain ?? opened.domain;
  const verbatim = edits.do_not_translate ?? opened.do_not_translate ?? false;
  const details = { definition: definition.trim(), domain: domain.trim() };
  const detailsChanged =
    details.definition !== opened.definition || details.domain !== opened.domain;
  const verbatimChanged = verbatim !== (opened.do_not_translate ?? false);

  const save = useMutation({
    mutationFn: async () => {
      // Two writes: the flag is governed, and its refusal must not hold back
      // the definition and domain.
      let from = opened;
      const write = async (patch: ConceptDetailsPatch) => {
        const saved = await source.saveDetails(from, patch);
        from = saved ?? from;
        onSaved(saved);
        if (saved) setEdits((prev) => without(prev, edits, patch));
      };
      if (detailsChanged) await write(details);
      if (verbatimChanged) await write({ do_not_translate: verbatim });
    },
    onError: onRefused,
  });

  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="space-y-1.5">
        <Label htmlFor="concept-definition" className="text-xs">
          Definition
        </Label>
        <Textarea
          id="concept-definition"
          rows={2}
          value={definition}
          onChange={(e) => change({ definition: e.target.value })}
        />
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="concept-domain" className="text-xs">
          Domain
        </Label>
        <Input
          id="concept-domain"
          value={domain}
          onChange={(e) => change({ domain: e.target.value })}
        />
      </div>
      <div className="flex items-center gap-2">
        <input
          id="concept-dnt"
          type="checkbox"
          checked={verbatim}
          onChange={(e) => change({ do_not_translate: e.target.checked })}
        />
        <Label htmlFor="concept-dnt" className="text-xs">
          Do not translate
        </Label>
        <Button
          type="submit"
          size="sm"
          className="ml-auto"
          disabled={save.isPending || (!detailsChanged && !verbatimChanged)}
        >
          Save
        </Button>
      </div>
      {save.error && !isGovernedEditError(save.error) ? (
        <ErrorNotice variant="inline" error={save.error} title={t("The concept was not saved")} />
      ) : null}
    </form>
  );
}

/** The edits a save leaves: those made while it ran. */
function without(
  now: ConceptDetailsPatch,
  sent: ConceptDetailsPatch,
  saved: ConceptDetailsPatch,
): ConceptDetailsPatch {
  return Object.fromEntries(
    Object.entries(now).filter(
      ([field, value]) => !(field in saved) || value !== sent[field as keyof ConceptDetailsPatch],
    ),
  );
}
