import { useId, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Input,
  Label,
  LocaleLabel,
  Textarea,
  ToggleGroup,
  ToggleGroupItem,
  type ReviewTermHitView,
} from "@neokapi/ui-primitives";
import { ErrorNotice } from "../errors";
import { useAddTerm, type NewTerm } from "../hooks/useAddTerm";
import { useCallerPermissions } from "../hooks/useCallerPermissions";
import { useLocales } from "../hooks/useLocales";

export interface AddTermDialogProps {
  projectId: string;
  /** The words the reader selected. */
  words: string;
  sourceLocale: string;
  /** The language the term can be given a translation in. */
  locale?: string;
  /** What the terms already hold of the text the words are from. */
  known?: readonly ReviewTermHitView[];
  onClose: () => void;
  /** Once the term is written, with what came of it. */
  onAdded: (message: string) => void;
  /** Takes the focus once the dialog is gone. */
  onCloseAutoFocus?: (event: Event) => void;
}

/**
 * Adds words of the original to the terms of a project: with their translation,
 * as a name that stays as it is, or as words not to use. The last two change
 * what every text is checked against, so they wait for approval, and only a
 * person who may write the terms is offered them. From anybody else a term is a
 * suggestion.
 */
export function AddTermDialog({
  projectId,
  words,
  sourceLocale,
  locale,
  known = [],
  onClose,
  onAdded,
  onCloseAutoFocus,
}: AddTermDialogProps) {
  const id = useId();
  const { can } = useCallerPermissions(projectId);
  const { getDisplayName } = useLocales();
  const add = useAddTerm(projectId);
  const [term, setTerm] = useState(words);
  const [chosen, setChosen] = useState<NewTerm["use"]>("use");
  const [translation, setTranslation] = useState("");
  const [definition, setDefinition] = useState("");

  const writes = can("manage_terms");
  const text = term.trim();
  const same = known.find((k) => k.term.toLocaleLowerCase() === text.toLocaleLowerCase());
  // A term the project uses takes the translation it has none of yet.
  const held =
    same && locale && !same.keep && !same.avoid && !same.renderings?.length ? same.id : undefined;
  const use = held ? "use" : chosen;
  const said = translation.trim();
  const ready = text !== "" && (!held || said !== "") && !add.isPending;

  const submit = () => {
    if (!ready) return;
    add.mutate(
      {
        text,
        sourceLocale,
        use,
        ...(locale && said && { translation: { text: said, locale } }),
        definition: definition.trim(),
        held,
      },
      {
        onSuccess: (outcome) => {
          onAdded(
            outcome === "holds" ? t("Added to the terms.") : t("Suggested. It waits for approval."),
          );
          onClose();
        },
      },
    );
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        data-slot="add-term"
        aria-describedby={undefined}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <form
          className="contents"
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("Add a term")}</DialogTitle>
          </DialogHeader>

          <div className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor={`${id}-term`} className="flex items-center gap-1.5">
                {t("Term")}
                <LocaleLabel locale={sourceLocale} source className="font-normal" />
              </Label>
              <Input
                id={`${id}-term`}
                value={term}
                onChange={(e) => setTerm(e.target.value)}
                aria-describedby={same && `${id}-known`}
              />
              {same && (
                <p id={`${id}-known`} className="text-xs text-warning-ink">
                  {same.renderings?.length ? (
                    <>
                      {t("Already a term:")}{" "}
                      <span translate="no">{same.renderings.join(", ")}</span>
                    </>
                  ) : same.keep ? (
                    t("Already a term: do not translate")
                  ) : same.avoid ? (
                    t("Already a term: do not use")
                  ) : held && locale ? (
                    t("Already a term, with no translation into {language}", {
                      language: getDisplayName(locale),
                    })
                  ) : (
                    t("Already a term")
                  )}
                </p>
              )}
            </div>

            {writes && !held && (
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                aria-label={t("What to do with it")}
                value={use}
                onValueChange={(v) => v && setChosen(v as NewTerm["use"])}
              >
                <ToggleGroupItem value="use">
                  {locale ? t("Translate", "what to do with a term") : t("Use")}
                </ToggleGroupItem>
                <ToggleGroupItem value="keep">{t("Do not translate")}</ToggleGroupItem>
                <ToggleGroupItem value="avoid">{t("Do not use")}</ToggleGroupItem>
              </ToggleGroup>
            )}

            {locale && use === "use" && (
              <div className="space-y-1.5">
                <Label htmlFor={`${id}-translation`} className="flex items-center gap-1.5">
                  {t("Translation")}
                  <LocaleLabel locale={locale} className="font-normal" />
                </Label>
                <Input
                  id={`${id}-translation`}
                  lang={locale}
                  dir="auto"
                  autoFocus
                  value={translation}
                  onChange={(e) => setTranslation(e.target.value)}
                />
              </div>
            )}

            {!held && (
              <div className="space-y-1.5">
                <Label htmlFor={`${id}-definition`}>{t("Definition (optional)")}</Label>
                <Textarea
                  id={`${id}-definition`}
                  rows={2}
                  value={definition}
                  onChange={(e) => setDefinition(e.target.value)}
                />
              </div>
            )}

            {add.error && (
              <ErrorNotice error={add.error} title={t("The term was not added")} variant="inline" />
            )}
          </div>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("Cancel")}
            </Button>
            <Button type="submit" disabled={!ready}>
              {writes && use === "use" ? t("Add") : t("Suggest")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
