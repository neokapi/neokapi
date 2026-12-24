// ConceptEditDialog edits one concept (AD-021): its definition, domain and
// do-not-translate flag, and each term's status. An ordinary change, such as a
// definition or proposed → approved, lands at once. The server refuses a governed
// one (to or from forbidden or preferred, do-not-translate); the dialog then
// closes and the source's onGovernedEdit raises the prompt to send it for review.
import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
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
import type { Term, TermStatus } from "@neokapi/concept-ui";
import { TERM_STATUSES, TERM_STATUS_LABEL, useConceptName } from "@neokapi/concept-ui";
import { ErrorNotice } from "../../errors";
import { useAnalytics } from "../../context/AnalyticsContext";
import { AnalyticsEvents } from "../../analytics-events";
import type { ConceptInfo } from "../../types/api";
import {
  conceptFromInfo,
  isGovernedEditError,
  termFromInfo,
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

export function ConceptEditDialog({
  concept,
  source,
  open,
  onOpenChange,
  onApplied,
}: ConceptEditDialogProps) {
  const { capture } = useAnalytics();
  const [terms, setTerms] = useState<Term[]>(() => concept.terms.map(termFromInfo));
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [error, setError] = useState<{ title: string; cause?: unknown } | null>(null);
  // Named for the message placeholder it fills: the extracted key covers the
  // placeholder name, so renaming this orphans the string's translations.
  const primaryName = useConceptName(conceptFromInfo(concept));

  // Re-seed from the concept whenever the dialog (re)opens for a concept.
  useEffect(() => {
    if (open) {
      setTerms(concept.terms.map(termFromInfo));
      setError(null);
    }
  }, [open, concept]);

  const changeStatus = async (term: Term, status: TermStatus) => {
    if (!source.setTermStatus || status === term.status) return;
    const key = `${term.locale}:${term.text}`;
    setBusyKey(key);
    setError(null);
    try {
      await source.setTermStatus(concept.id, { locale: term.locale, text: term.text }, status);
      capture(AnalyticsEvents.glossarySaved, { status, locale: term.locale });
      setTerms((prev) =>
        prev.map((t) => (t.locale === term.locale && t.text === term.text ? { ...t, status } : t)),
      );
      onApplied?.();
    } catch (caught) {
      if (isGovernedEditError(caught)) {
        // The source raised the prompt to send it for review: make way for it.
        onOpenChange(false);
        return;
      }
      setError({ title: "Couldn't change the term status", cause: caught });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Edit “{primaryName}”</DialogTitle>
          <DialogDescription>
            Banning or promoting a term, and changing do-not-translate, needs a review.
          </DialogDescription>
        </DialogHeader>

        <ConceptDetailsForm
          key={concept.id}
          concept={concept}
          source={source}
          onApplied={onApplied}
          onGoverned={() => onOpenChange(false)}
        />

        {terms.length === 0 ? (
          <p className="py-4 text-sm text-muted-foreground">This concept has no terms to edit.</p>
        ) : (
          <ul className="space-y-2">
            {terms.map((term) => {
              const key = `${term.locale}:${term.text}`;
              return (
                <li
                  key={key}
                  className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2"
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                      {term.locale}
                    </Badge>
                    <span className="truncate text-sm font-medium text-foreground">
                      {term.text}
                    </span>
                  </span>
                  <Select
                    value={term.status}
                    onValueChange={(value) => void changeStatus(term, value as TermStatus)}
                    disabled={busyKey === key}
                  >
                    <SelectTrigger
                      size="sm"
                      className="w-40"
                      aria-label={`Status for ${term.text}`}
                    >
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
              );
            })}
          </ul>
        )}

        {error && <ErrorNotice title={error.title} error={error.cause} variant="inline" />}

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={() => onOpenChange(false)}>
            Done
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** The concept's own fields. Saving writes what changed. */
function ConceptDetailsForm({
  concept,
  source,
  onApplied,
  onGoverned,
}: {
  concept: ConceptInfo;
  source: WorkspaceConceptSource;
  onApplied?: () => void;
  onGoverned: () => void;
}) {
  const [definition, setDefinition] = useState(concept.definition);
  const [domain, setDomain] = useState(concept.domain);
  const [verbatim, setVerbatim] = useState(concept.do_not_translate ?? false);
  const detailsChanged =
    definition.trim() !== concept.definition || domain.trim() !== concept.domain;
  const verbatimChanged = verbatim !== (concept.do_not_translate ?? false);

  const save = useMutation({
    mutationFn: async () => {
      // Two writes: the flag is governed, and its refusal must not hold back
      // the definition and domain.
      if (detailsChanged) {
        await source.updateDetails(concept.id, {
          definition: definition.trim(),
          domain: domain.trim(),
        });
        onApplied?.();
      }
      if (verbatimChanged) {
        await source.updateDetails(concept.id, { do_not_translate: verbatim });
        onApplied?.();
      }
    },
    onError: (error) => {
      if (isGovernedEditError(error)) onGoverned();
    },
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
          onChange={(e) => setDefinition(e.target.value)}
        />
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="concept-domain" className="text-xs">
          Domain
        </Label>
        <Input id="concept-domain" value={domain} onChange={(e) => setDomain(e.target.value)} />
      </div>
      <div className="flex items-center gap-2">
        <input
          id="concept-dnt"
          type="checkbox"
          checked={verbatim}
          onChange={(e) => setVerbatim(e.target.checked)}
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
        <ErrorNotice variant="inline" error={save.error} title="The concept was not saved" />
      ) : null}
    </form>
  );
}
