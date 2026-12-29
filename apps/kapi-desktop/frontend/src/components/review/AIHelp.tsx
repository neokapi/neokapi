// What a model can do with a translation in review: fix what the checks found,
// write it again after an instruction, or explain it. Each is an act of the
// person, and the only way this page reaches a model. A new wording is a
// proposal beside the one in force, and Accept saves it as an edit is saved.

import { useState, type ReactNode } from "react";
import { Check, Loader2, Sparkles, X } from "lucide-react";
import type { BlockRead, CodeRead, ValueChange } from "@neokapi/contract-types";
import { PlaceholderText, editionContent, setContentOps, type ChangeSender } from "@neokapi/editor";
import {
  Button,
  Card,
  CardContent,
  ChangedValues,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  RunText,
  directionAttrs,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../../hooks/useApi";
import type {
  AIActivityEntry,
  ReviewAIActionKind,
  ReviewAIActionResult,
  ReviewItem,
  ReviewUnitDetail,
} from "../../types/api";
import { AIExchangeDisclosure } from "../AIExchangeView";
import { useError } from "../ErrorBanner";

export type RunAIAction = (
  item: ReviewItem,
  action: ReviewAIActionKind,
  instruction: string,
) => Promise<ReviewAIActionResult | null>;

export interface AIHelpProps {
  tabID: string;
  item: ReviewItem;
  read: BlockRead | undefined;
  unit: ReviewUnitDetail | undefined;
  /** The codes of both texts, each with the words it is shown by. */
  codes?: Readonly<Record<string, CodeRead>>;
  /** Saves the wording a person accepts. */
  sender: ChangeSender;
  /** Told while the question is open, so the page leaves the keys to it. */
  onAsking: (asking: boolean) => void;
  /** Stands in for the backend in stories and tests. */
  run?: RunAIAction;
}

/** What the last action answered, with the calls it made. */
interface Answer {
  proposal?: { text: string; edit?: string; changed?: ValueChange[] };
  explanation?: string;
  exchanges: AIActivityEntry[];
}

export function AIHelp({ tabID, item, read, unit, codes, sender, onAsking, run }: AIHelpProps) {
  const { showError } = useError();
  const [busy, setBusy] = useState<ReviewAIActionKind>();
  const [answer, setAnswer] = useState<Answer>();
  const [asking, setAsking] = useState(false);
  const ask = (on: boolean) => {
    setAsking(on);
    onAsking(on);
  };

  const act = async (action: ReviewAIActionKind, instruction = "") => {
    if (busy) return;
    setBusy(action);
    setAnswer(undefined);
    try {
      const res = run
        ? await run(item, action, instruction)
        : await api.reviewAIAction(tabID, item.locale, item.file, item.key, action, instruction);
      if (!res) return;
      setAnswer({
        exchanges: res.exchanges ?? [],
        ...(action === "explain"
          ? { explanation: res.explanation ?? "" }
          : res.proposed_target && {
              proposal: {
                text: res.proposed_target,
                edit: res.proposed_edit,
                changed: res.changed_values,
              },
            }),
      });
    } catch (err) {
      showError(t("The request to the model failed"), err);
    } finally {
      setBusy(undefined);
    }
  };

  const accept = async (proposal: NonNullable<Answer["proposal"]>) => {
    const content = read && editionContent(read);
    if (!content) return;
    const res = await sender.send(
      setContentOps(content, [{ text: proposal.edit ?? proposal.text }]),
    );
    if (res?.status === "applied") setAnswer(undefined);
  };

  const canWrite = !!read?.ops.includes("set_content");
  const button = (
    action: ReviewAIActionKind,
    slot: string,
    label: string,
    disabled: boolean,
    onClick: () => void = () => void act(action),
  ) => (
    <Button
      variant="outline"
      size="xs"
      onClick={onClick}
      disabled={disabled || !!busy || sender.busy}
      data-slot={slot}
    >
      {busy === action ? <Loader2 className="animate-spin" /> : <Sparkles />}
      {label}
    </Button>
  );

  return (
    <>
      <div className="flex flex-wrap items-center gap-2" data-slot="review-ai-actions">
        {button("fix-findings", "review-ai-fix", t("Fix with AI"), !canWrite)}
        {button("retranslate", "review-ai-retranslate", t("Retranslate…"), !canWrite, () =>
          ask(true),
        )}
        {button("explain", "review-ai-explain", t("Explain"), !unit)}
      </div>

      {answer?.proposal && unit && (
        <Card data-slot="review-ai-proposal">
          <CardContent className="space-y-2 p-3">
            <div className="text-xs font-medium">{t("AI proposal")}</div>
            <div className="space-y-1 text-sm">
              {/* The wording in force is drawn neutrally: a proposal is an offer,
                  and red would say that a check rejected the reviewer's text. */}
              <Wording label={t("Current")} className="bg-muted/40">
                <span
                  className="whitespace-pre-wrap"
                  translate="no"
                  {...directionAttrs(unit.locale)}
                >
                  {unit.target_runs?.length ? <RunText runs={unit.target_runs} /> : unit.target}
                </span>
              </Wording>
              <Wording label={t("Proposed")} className="border-primary/30 bg-primary/5">
                {answer.proposal.edit !== undefined ? (
                  <PlaceholderText
                    text={answer.proposal.edit}
                    codes={codes}
                    locale={unit.locale}
                    className="whitespace-pre-wrap"
                  />
                ) : (
                  <span
                    className="whitespace-pre-wrap"
                    translate="no"
                    {...directionAttrs(unit.locale)}
                  >
                    {answer.proposal.text}
                  </span>
                )}
              </Wording>
            </div>
            <ChangedValues values={answer.proposal.changed} />
            <div className="flex items-center justify-end gap-2">
              <Button
                variant="outline"
                size="xs"
                onClick={() => setAnswer(undefined)}
                disabled={sender.busy}
                data-slot="review-ai-discard"
              >
                {t("Discard")}
              </Button>
              <Button
                size="xs"
                onClick={() => void accept(answer.proposal!)}
                disabled={sender.busy}
                data-slot="review-ai-accept"
              >
                {sender.busy ? <Loader2 className="animate-spin" /> : <Check />}
                {t("Accept")}
              </Button>
            </div>
            <AIExchangeDisclosure entries={answer.exchanges} />
          </CardContent>
        </Card>
      )}

      {answer?.explanation !== undefined && (
        <Card data-slot="review-ai-explanation">
          <CardContent className="space-y-1 p-3">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium">{t("AI explanation")}</span>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t("Close")}
                onClick={() => setAnswer(undefined)}
              >
                <X />
              </Button>
            </div>
            <div className="whitespace-pre-wrap text-xs">{answer.explanation}</div>
            <AIExchangeDisclosure entries={answer.exchanges} />
          </CardContent>
        </Card>
      )}

      {asking && (
        <AskInstruction
          onClose={() => ask(false)}
          onAnswer={(instruction) => {
            ask(false);
            void act("retranslate", instruction);
          }}
        />
      )}
    </>
  );
}

function Wording({
  label,
  className,
  children,
}: {
  label: string;
  className: string;
  children: ReactNode;
}) {
  return (
    <div className={`rounded-md border px-2 py-1 ${className}`}>
      <span className="mr-1.5 text-[11px] text-muted-foreground">{label}</span>
      {children}
    </div>
  );
}

/** Asks what the new translation should do differently. */
function AskInstruction({
  onClose,
  onAnswer,
}: {
  onClose: () => void;
  onAnswer: (instruction: string) => void;
}) {
  const [value, setValue] = useState("");
  const said = value.trim();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="w-[26rem] max-w-[90vw] sm:max-w-[26rem]" data-slot="review-ask">
        <DialogHeader>
          <DialogTitle>{t("Retranslate with AI")}</DialogTitle>
        </DialogHeader>
        <label className="space-y-1.5 text-xs">
          <span className="text-muted-foreground">{t("What should change?")}</span>
          <textarea
            autoFocus
            className="min-h-20 w-full resize-y rounded-md border bg-background p-2 text-sm"
            value={value}
            placeholder={t("e.g. more informal, or keep it under 40 characters")}
            onChange={(e) => setValue(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== "Enter" || !(e.metaKey || e.ctrlKey) || e.repeat || !said) return;
              e.preventDefault();
              onAnswer(value);
            }}
            data-slot="review-ask-input"
          />
        </label>
        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose}>
            {t("Cancel")}
          </Button>
          <Button
            size="sm"
            disabled={!said}
            onClick={() => onAnswer(value)}
            data-slot="review-ask-confirm"
          >
            {t("Retranslate")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
