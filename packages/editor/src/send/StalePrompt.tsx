import { RefreshCw, TriangleAlert } from "lucide-react";
import { Alert, AlertDescription, AlertTitle, Button } from "@neokapi/ui-primitives";
import type { CodeRead, CurrentEdition, StructureRead } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";

import { ABSENT_REVISION } from "../changes";
import { EditionText } from "../views/EditionText";
import type { ChangeAction } from "./useChangeSender";

/** A change on one translation, as the prompt speaks of it. */
export interface StaleTranslation {
  /** What the person was doing. */
  action: ChangeAction;
  /** The translation's language, as the reader names it. */
  language: string;
  /** For a save: the wording the person meant to apply, in placeholder form. */
  mine?: string;
  /** The plurals and selects of `mine`, each with every branch. */
  mineStructures?: readonly StructureRead[];
}

export interface StalePromptProps {
  /** The edition as it stands now, from the change service's stale refusal. */
  current: CurrentEdition;
  /**
   * The original changed, and not the translation decided on (PendingStale):
   * the prompt says that nothing was decided, and offers only to close.
   */
  original?: boolean;
  /** The codes that type the current text's chips. */
  codes?: Readonly<Record<string, CodeRead>>;
  /** The language the text is written in. */
  locale?: string;
  /**
   * The change was on a translation: the prompt names the language and what
   * the person was doing, and shows their version beside the current one.
   */
  translation?: StaleTranslation;
  /** What applying again does, said in the button. */
  reapplyLabel?: string;
  /**
   * Apply the same change over the current text. Absent when the change
   * cannot be applied to the text as it stands, which `note` says why.
   */
  onReapply?: () => void;
  /** Why the change is not offered again over the current text. */
  note?: string;
  /** Keep the current text and drop the change. */
  onDiscard: () => void;
  busy?: boolean;
}

function intro(action: ChangeAction): string {
  switch (action) {
    case "save":
      return t(
        "Someone saved a different translation after you opened this block. Your edit has not been saved.",
      );
    case "establish":
      return t(
        "Someone changed this translation after you opened it, so your approval was not recorded. Read the translation as it stands before you approve it.",
      );
    case "reject":
      return t(
        "Someone changed this translation after you opened it, so your rejection was not recorded. Read the translation as it stands before you reject it.",
      );
    case "withdraw":
      return t(
        "Someone changed this translation after you opened it, so your decision was not recorded. Read the translation as it stands before you decide.",
      );
  }
}

function reapplyLabelFor(action: ChangeAction): string {
  switch (action) {
    case "save":
      return t("Save my version");
    case "establish":
      return t("Approve this version");
    case "reject":
      return t("Reject this version");
    case "withdraw":
      return t("Withdraw this version");
  }
}

/**
 * The content changed between the moment it was read and the moment the change
 * was sent: someone saved the file in an editor, a run rewrote it, or another
 * surface changed it. Nothing was written. The prompt shows the text as it
 * stands and asks before applying the change over it. A decision on a
 * translation someone removed has nothing to apply to, so the prompt offers
 * only to close. Neither has one whose original changed: the screen shows the
 * new original, which the person reads the translation against.
 */
export function StalePrompt(props: StalePromptProps) {
  if (props.original) return <OriginalChangedPrompt {...props} />;
  return props.translation ? (
    <TranslationStalePrompt {...props} translation={props.translation} />
  ) : (
    <TextStalePrompt {...props} />
  );
}

function OriginalChangedPrompt({ onDiscard, busy }: StalePromptProps) {
  return (
    <Alert variant="warning" data-slot="original-changed-prompt">
      <TriangleAlert aria-hidden />
      <AlertTitle>{t("The original changed since you opened this text")}</AlertTitle>
      <AlertDescription>
        <p>
          {t(
            "Nothing was decided. You see the new original now. Read the translation against it before you decide.",
          )}
        </p>
        <Button
          variant="outline"
          size="xs"
          onClick={onDiscard}
          disabled={busy}
          data-slot="original-changed-close"
        >
          {t("Close")}
        </Button>
      </AlertDescription>
    </Alert>
  );
}

function TextStalePrompt({
  current,
  codes,
  locale,
  reapplyLabel,
  onReapply,
  note,
  onDiscard,
  busy,
}: StalePromptProps) {
  return (
    <Alert variant="warning" data-slot="stale-prompt">
      <TriangleAlert aria-hidden />
      <AlertTitle>{t("Changed since you opened it")}</AlertTitle>
      <AlertDescription>
        <p>{t("Nothing was saved. This is the text as it stands now:")}</p>
        <div className="my-2 w-full rounded-md border bg-muted/40 px-2 py-1.5 text-foreground">
          <EditionText
            text={current.text ?? ""}
            structures={current.structures}
            codes={codes}
            locale={locale}
            data-slot="stale-prompt-current"
          />
        </div>
        {note && (
          <p className="mb-2" data-slot="stale-prompt-note">
            {note}
          </p>
        )}
        <div className="flex flex-wrap items-center gap-2">
          {onReapply && (
            <Button size="xs" onClick={onReapply} disabled={busy} data-slot="stale-prompt-reapply">
              {reapplyLabel ?? t("Apply my change over it")}
            </Button>
          )}
          <Button
            variant="outline"
            size="xs"
            onClick={onDiscard}
            disabled={busy}
            data-slot="stale-prompt-discard"
          >
            <RefreshCw size={12} />
            {t("Keep the current text")}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}

function TranslationStalePrompt({
  current,
  codes,
  locale,
  translation,
  reapplyLabel,
  onReapply,
  onDiscard,
  busy,
}: StalePromptProps & { translation: StaleTranslation }) {
  const { action, language, mine } = translation;
  const removed = action !== "save" && current.rev === ABSENT_REVISION;
  return (
    <Alert variant="warning" data-slot="stale-prompt" data-testid="stale-prompt">
      <TriangleAlert aria-hidden />
      <AlertTitle>{t("This translation changed since you opened it")}</AlertTitle>
      <AlertDescription>
        <p>
          {removed
            ? t(
                "Someone removed this translation after you opened it, so your decision was not recorded. There is no translation left to decide on.",
              )
            : intro(action)}
        </p>
        <section className="my-2 w-full space-y-1">
          <h3 className="text-xs font-medium">{t("{language} now", { language })}</h3>
          <div
            className="rounded-md border bg-muted/40 px-2 py-1.5 text-foreground"
            data-testid="stale-current"
          >
            <EditionText
              text={current.text ?? ""}
              structures={current.structures}
              codes={codes}
              locale={locale}
            />
          </div>
        </section>
        {action === "save" && mine !== undefined && (
          <section className="mb-2 w-full space-y-1">
            <h3 className="text-xs font-medium">{t("Your version")}</h3>
            <div
              className="rounded-md border border-primary/40 bg-primary/5 px-2 py-1.5 text-foreground"
              data-testid="stale-mine"
            >
              <EditionText
                text={mine}
                structures={translation.mineStructures}
                codes={codes}
                locale={locale}
              />
            </div>
          </section>
        )}
        <div className="flex flex-wrap items-center gap-2">
          {!removed && onReapply && (
            <Button size="xs" onClick={onReapply} disabled={busy} data-testid="stale-reapply">
              {reapplyLabel ?? reapplyLabelFor(action)}
            </Button>
          )}
          <Button
            variant="outline"
            size="xs"
            onClick={onDiscard}
            disabled={busy}
            data-testid="stale-keep"
          >
            {removed ? t("Close") : t("Keep the current translation")}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}
