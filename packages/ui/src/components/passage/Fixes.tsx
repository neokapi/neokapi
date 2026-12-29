import type { PassageMark } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { ArrowRight, Check, Clock, Wand2 } from "lucide-react";
import * as React from "react";
import { DirectionalText } from "../../lib/text-direction";
import { LoadingSpinner } from "../LoadingSpinner";
import { Button } from "../ui/button";
import type { PlacedText } from "./place";
import styles from "./PassageView.module.css";

/** What became of the fixes a reader sent. */
export type FixOutcome =
  | {
      status: "written";
      /** How many translations were made from the text as it was. */
      outdated?: number;
    }
  | {
      status: "proposed";
      /** How many texts could not be proposed. */
      left?: number;
    }
  | { status: "refused"; reason: string };

/** What a host does with the fixes a passage's marks carry. */
export interface PassageFixes {
  /**
   * What sending a mark's fix does: it writes the words, or proposes them to
   * somebody who may. Nothing for a reader who may do neither, who sees the
   * mark alone.
   */
  how: (mark: PassageMark) => "write" | "propose" | undefined;
  /**
   * Sends the fixes of one text together. Once they are written the host gives a
   * passage with the text as it is now.
   */
  send: (marks: readonly PassageMark[]) => Promise<FixOutcome>;
}

/** One fix: the words that go, and the words in their place. */
interface Fix {
  key: string;
  mark: PassageMark;
  how: "write" | "propose";
  from: string;
  to: string;
  start: number;
}

/** Fixes that were sent, as they stay on the page. */
interface Sent {
  fixes: readonly Fix[];
  /** The text they were read from. */
  rev: string;
  outcome?: FixOutcome;
}

/** The fixes a reader can send for a text, in the order of its words. */
function fixesOf(placed: PlacedText, how: PassageFixes["how"]): Fix[] {
  return placed.marks.flatMap(({ mark, start, end }) => {
    const what = mark.fix && how(mark);
    if (!mark.fix || !what) return [];
    const from = placed.text.slice(start, end);
    const to = mark.fix.edits.map((e) => e.text).join("");
    return from ? [{ key: `${start}:${from}:${to}`, mark, how: what, from, to, start }] : [];
  });
}

/**
 * The fixes of one text, beneath it: which words go and which come, with the
 * button that does it. A fix that was sent stays where it stood and says what
 * became of it, so the text above it changes and nothing else moves.
 */
export function UnitFixes({
  placed,
  rev,
  proposed,
  fixes,
  onSend,
}: {
  placed: PlacedText;
  /** The revision of the text as it is drawn. */
  rev: string;
  /** Somebody has proposed another wording of this text already. */
  proposed: boolean;
  fixes: PassageFixes;
  /** Told when the reader sends one, before anything changes. */
  onSend: () => void;
}): React.ReactElement | null {
  const [sent, setSent] = React.useState<readonly Sent[]>([]);
  const root = React.useRef<HTMLUListElement>(null);
  const live = fixesOf(placed, fixes.how);
  // What was sent about the text on screen is still in its marks. The host's
  // next passage has the text as it is now.
  const waiting = sent.filter((s) => s.rev === rev && s.outcome?.status !== "refused");
  const gone = new Set(waiting.flatMap((s) => s.fixes.map((f) => f.key)));
  const open = live.filter((f) => !gone.has(f.key));
  // A fix names the revision it was read from, so the next one waits for the
  // text that has the last one in it.
  const busy = waiting.some((s) => s.outcome?.status !== "proposed");
  const settled = sent.filter((s) => s.outcome?.status !== "refused");
  const toPropose = open.filter((f) => f.how === "propose");
  if (open.length === 0 && settled.length === 0) return null;

  const send = async (which: readonly Fix[]) => {
    onSend();
    const mine: Sent = { fixes: which, rev };
    const keys = new Set(which.map((f) => f.key));
    // A second attempt replaces what the first one said.
    setSent((was) => [
      ...was.filter(
        (s) => s.outcome?.status !== "refused" || !s.fixes.some((f) => keys.has(f.key)),
      ),
      mine,
    ]);
    // The button the reader pressed is going, and the keyboard stays here.
    root.current?.focus({ preventScroll: true });
    const outcome = await fixes.send(which.map((f) => f.mark)).catch((error: unknown) => ({
      status: "refused" as const,
      reason: error instanceof Error ? error.message : String(error),
    }));
    setSent((was) => was.map((s) => (s === mine ? { ...mine, outcome } : s)));
  };

  const refusal = (f: Fix) =>
    sent.find((s) => s.outcome?.status === "refused" && s.fixes.some((o) => o.key === f.key))
      ?.outcome;
  const rows = [
    ...settled.flatMap((s) => s.fixes.map((fix) => ({ fix, sent: s }))),
    ...open.map((fix) => ({ fix, sent: undefined })),
  ].sort((a, b) => a.fix.start - b.fix.start);

  return (
    <ul
      ref={root}
      tabIndex={-1}
      className={styles.fixes}
      aria-label={t("Fixes for this block")}
      // A press here is about the fix, and chooses no other place.
      onClick={(e) => e.stopPropagation()}
    >
      {rows.map(({ fix, sent: was }, i) => {
        const refused = was ? undefined : refusal(fix);
        return (
          <li
            key={`${was ? i : "open"}:${fix.key}`}
            className={styles.fix}
            data-passage-fix={was?.outcome?.status ?? "open"}
          >
            <Words fix={fix} locale={placed.locale} />
            {was ? (
              <Became sent={was} />
            ) : (
              fix.how === "write" && (
                <Button
                  size="xs"
                  variant="outline"
                  disabled={busy}
                  aria-label={t("Fix: write “{to}” in place of “{from}”", {
                    to: fix.to,
                    from: fix.from,
                  })}
                  onClick={() => void send([fix])}
                >
                  <Wand2 aria-hidden />
                  {t("Fix", "a button: change the words of a text")}
                </Button>
              )
            )}
            {refused?.status === "refused" && (
              <span role="alert" className="basis-full text-xs text-warning-ink">
                {refused.reason}
              </span>
            )}
          </li>
        );
      })}
      {toPropose.length > 0 && (
        <li>
          {proposed ? (
            <span className={styles.became}>
              <Clock aria-hidden />
              {t("A new wording of this block waits for approval")}
            </span>
          ) : (
            <Button
              size="xs"
              variant="outline"
              disabled={busy}
              onClick={() => void send(toPropose)}
            >
              <Wand2 aria-hidden />
              {t("{count, plural, one {Suggest this change} other {Suggest these changes}}", {
                count: toPropose.length,
              })}
            </Button>
          )}
        </li>
      )}
    </ul>
  );
}

/** The words that go and the words that come. */
function Words({ fix, locale }: { fix: Fix; locale?: string }): React.ReactElement {
  return (
    <span className={styles.fixWords}>
      <DirectionalText locale={locale} translate="no">
        <del>{fix.from}</del>
      </DirectionalText>
      <ArrowRight aria-hidden className="size-3 shrink-0 rtl:rotate-180" />
      <span className="sr-only">{t("becomes", "the words of a text before and after a fix")}</span>
      <DirectionalText locale={locale} translate="no">
        <ins>{fix.to}</ins>
      </DirectionalText>
    </span>
  );
}

/** What became of a fix that was sent. */
function Became({ sent }: { sent: Sent }): React.ReactElement {
  return (
    <span role="status" className={styles.became}>
      {sent.outcome ? <FixSaid outcome={sent.outcome} /> : <LoadingSpinner size="sm" />}
    </span>
  );
}

/** What became of the fixes a reader sent, in words. */
export function FixSaid({ outcome }: { outcome: FixOutcome }): React.ReactElement {
  switch (outcome.status) {
    case "written":
      return (
        <>
          <Check aria-hidden />
          {outcome.outdated
            ? t(
                "{count, plural, one {Fixed. # translation needs an update.} other {Fixed. # translations need an update.}}",
                { count: outcome.outdated },
              )
            : t("Fixed", "what became of a fix")}
        </>
      );
    case "proposed":
      return (
        <>
          <Clock aria-hidden />
          {outcome.left
            ? t(
                "{count, plural, one {Suggested, except for # block. It waits for approval.} other {Suggested, except for # blocks. It waits for approval.}}",
                { count: outcome.left },
              )
            : t("Suggested. It waits for approval.")}
        </>
      );
    case "refused":
      return <>{outcome.reason}</>;
  }
}
