import { ShieldAlert } from "lucide-react";
import { Alert, AlertDescription, AlertTitle, Button } from "@neokapi/ui-primitives";
import type { ChangeFinding } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";

import { PlaceholderText } from "../views/PlaceholderText";

/** A save of one translation, as the prompt speaks of it. */
export interface GateTranslation {
  /** The translation's language, as the reader names it. */
  language: string;
  /** The wording the person saved, in placeholder form. */
  mine?: string;
}

export interface GatePromptProps {
  /** What the project's checks found in the wording, from the gate_failed refusal. */
  findings: ChangeFinding[];
  /**
   * The save was of a translation: the prompt names the language and shows
   * the person's version.
   */
  translation?: GateTranslation;
  /** The language the wording is written in. */
  locale?: string;
  /**
   * Save the wording as it is. The change lands with its findings, and the
   * record of the edit lists them as overridden.
   */
  onOverride: () => void;
  /** Keep the editor open and change the wording instead. */
  onDismiss: () => void;
  busy?: boolean;
}

/**
 * The wording a person saved fails a project rule, so nothing was written.
 * The prompt lists what the check found and lets the person save the wording
 * anyway, a deliberate override the edit's record keeps, or go back to
 * editing.
 */
export function GatePrompt(props: GatePromptProps) {
  return props.translation ? (
    <TranslationGatePrompt {...props} translation={props.translation} />
  ) : (
    <WordingGatePrompt {...props} />
  );
}

function WordingGatePrompt({ findings, onOverride, onDismiss, busy }: GatePromptProps) {
  return (
    <Alert className="border-destructive/40" data-slot="gate-prompt">
      <ShieldAlert className="text-destructive" aria-hidden />
      <AlertTitle>{t("This wording fails a project rule")}</AlertTitle>
      <AlertDescription>
        <p>{t("Nothing was saved. The project's checks found:")}</p>
        <ul className="my-2 w-full space-y-1" data-slot="gate-prompt-findings">
          {findings.map((f, i) => (
            <li
              key={`${f.rule}:${i}`}
              className="rounded-md border bg-muted/40 px-2 py-1.5 text-foreground"
              data-slot="gate-prompt-finding"
            >
              <span className="font-mono text-[11px] text-muted-foreground" translate="no">
                {f.rule}
              </span>
              <span className="block">{f.message}</span>
            </li>
          ))}
        </ul>
        <p className="mb-2">
          {t("Saving anyway keeps this wording and records the findings beside the edit.")}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="xs"
            variant="destructive"
            onClick={onOverride}
            disabled={busy}
            data-slot="gate-prompt-override"
          >
            {t("Save anyway")}
          </Button>
          <Button
            variant="outline"
            size="xs"
            onClick={onDismiss}
            disabled={busy}
            data-slot="gate-prompt-dismiss"
          >
            {t("Keep editing")}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}

function TranslationGatePrompt({
  findings,
  translation,
  locale,
  onOverride,
  onDismiss,
  busy,
}: GatePromptProps & { translation: GateTranslation }) {
  const { language, mine } = translation;
  return (
    <Alert className="border-destructive/40" data-slot="gate-prompt" data-testid="gate-prompt">
      <ShieldAlert className="text-destructive" aria-hidden />
      <AlertTitle>{t("The checks found problems in this translation")}</AlertTitle>
      <AlertDescription>
        <p>
          {t(
            "Your {language} translation has not been saved. Change the wording, or save it as it is. Saving it anyway records these findings with the change.",
            { language },
          )}
        </p>
        <ul className="my-2 w-full space-y-1" data-testid="check-findings">
          {findings.length === 0 ? (
            <li>{t("The checks did not say what they found.")}</li>
          ) : (
            findings.map((f, i) => (
              <li
                key={`${f.rule}:${i}`}
                className="rounded-md border bg-muted/40 px-2 py-1.5 text-foreground"
                data-testid="check-finding"
              >
                <span className="mr-2 font-mono text-[11px] text-muted-foreground" translate="no">
                  {f.rule}
                </span>
                {f.message}
              </li>
            ))
          )}
        </ul>
        {mine !== undefined && (
          <section className="mb-2 w-full space-y-1">
            <h3 className="text-xs font-medium">{t("Your version")}</h3>
            <div
              className="rounded-md border border-primary/40 bg-primary/5 px-2 py-1.5 text-foreground"
              data-testid="check-findings-mine"
            >
              <PlaceholderText text={mine} locale={locale} />
            </div>
          </section>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="xs"
            variant="destructive"
            onClick={onOverride}
            disabled={busy}
            data-testid="findings-override"
          >
            {t("Save anyway")}
          </Button>
          <Button
            variant="outline"
            size="xs"
            onClick={onDismiss}
            disabled={busy}
            data-testid="findings-revise"
          >
            {t("Don't save")}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}
