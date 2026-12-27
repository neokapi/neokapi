// The rules that hold at a document, beside its text, in the order `kapi context
// <path>` prints them, and the mark that says what kind a rule or a finding is.

import type { ReactNode } from "react";
import { AudioLines, ListChecks, Lock } from "lucide-react";
import {
  ActorMark,
  Button,
  EmptyState,
  KindIcon,
  SectionHeading,
  SimpleTooltip,
  When,
  findingToneTextClass,
  type DigestKind,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { opens, type ScreenNavigation } from "./port";
import { RuleVoice } from "./RuleVoice";
import type { ReaderFile, ReaderRule } from "./types";

/** The digest kind a kind is drawn with, where one draws it. */
const DIGEST_KIND: Partial<Record<string, DigestKind>> = {
  name: "name",
  word: "word",
  note: "note",
};

/** The word a kind is named by. */
export function kindWord(kind: string): string {
  switch (kind) {
    case "name":
      return t("Name", "the kind of a finding or a rule");
    case "word":
      return t("Word", "the kind of a finding or a rule");
    case "tone":
      return t("Tone", "the kind of a finding or a rule");
    case "note":
      return t("Note", "the kind of a finding or a rule");
    case "keep":
      return t("Keep", "the kind of a rule: a wording that stays as it is here");
    case "placeholder":
      return t("Placeholder", "the kind of a finding");
    case "dnt":
      return t("Do not translate", "the kind of a finding");
    default:
      return kind;
  }
}

/** The icon a kind is drawn with. */
function KindGlyph({ kind }: { kind: string }) {
  const digest = DIGEST_KIND[kind];
  if (digest) return <KindIcon kind={digest} decorative />;
  if (kind === "tone") return <AudioLines aria-hidden className="size-3.5 shrink-0" />;
  if (kind === "keep") return <Lock aria-hidden className="size-3.5 shrink-0" />;
  return <ListChecks aria-hidden className="size-3.5 shrink-0" />;
}

/** A kind as a small mark and its word, in a column of its own. `short` leaves out the word. */
export function KindMark({ kind, short }: { kind: string; short?: boolean }) {
  if (short) {
    return (
      <SimpleTooltip content={kindWord(kind)}>
        <span
          role="img"
          aria-label={kindWord(kind)}
          className="mt-0.5 inline-flex text-muted-foreground"
        >
          <KindGlyph kind={kind} />
        </span>
      </SimpleTooltip>
    );
  }
  return (
    <span
      data-slot="reader-kind"
      data-kind={kind}
      className="inline-flex w-24 shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground"
    >
      <KindGlyph kind={kind} />
      <span className="truncate">{kindWord(kind)}</span>
    </span>
  );
}

/**
 * The rules the context answer for the file holds, in its order. `pending`
 * stands in their place until they are read.
 */
export function RulesHere({
  reader,
  nav,
  pending,
}: {
  reader: ReaderFile;
  nav: ScreenNavigation;
  pending?: ReactNode;
}) {
  const more = reader.rules_total - reader.rules.length;
  if (pending) {
    return (
      <section data-slot="reader-rules" className="space-y-2">
        <SectionHeading>Rules here</SectionHeading>
        {pending}
      </section>
    );
  }
  return (
    <section data-slot="reader-rules" className="space-y-2">
      <SectionHeading>Rules here</SectionHeading>
      {reader.attention.length > 0 && (
        <ul data-slot="reader-attention" className="space-y-1">
          {reader.attention.map((a) => (
            <li key={a} className={`text-xs ${findingToneTextClass("warning")}`}>
              {a}
            </li>
          ))}
        </ul>
      )}
      {reader.rules.length === 0 ? (
        <div data-slot="reader-rules-empty">
          <EmptyState
            title={t("No rules apply here yet.")}
            action={
              opens(nav, { kind: "rules" }) && (
                <Button size="sm" variant="outline" onClick={() => nav.navigate({ kind: "rules" })}>
                  Open Context
                </Button>
              )
            }
          />
        </div>
      ) : (
        <ul role="list" className="divide-y divide-border/60">
          {reader.rules.map((rule, i) => (
            <RuleRow key={`${rule.kind}:${rule.rule}:${i}`} rule={rule} />
          ))}
        </ul>
      )}
      {more > 0 && (
        <div data-slot="reader-rules-more" className="text-[11px] text-muted-foreground">
          {t("{count} more", "rules the margin does not list", { count: more })}
        </div>
      )}
    </section>
  );
}

/** One rule: its kind, the rule, and where it comes from or who recorded it. */
function RuleRow({ rule }: { rule: ReaderRule }) {
  const status =
    rule.status === "suggested"
      ? t("suggested", "a rule nobody has established")
      : rule.status === "contested"
        ? t("contested", "a rule another rule disagrees with")
        : "";
  return (
    <li
      data-slot="reader-rule"
      data-kind={rule.kind}
      data-status={rule.status}
      className="flex items-start gap-2 py-2"
    >
      <KindMark kind={rule.kind} short />
      <div className="min-w-0 flex-1 space-y-0.5">
        {rule.voice ? (
          <RuleVoice voice={rule.voice} line={rule.rule} />
        ) : (
          <div className="text-sm">{rule.rule}</div>
        )}
        {(status || rule.from || rule.by || rule.at) && <RuleMeta rule={rule} status={status} />}
      </div>
    </li>
  );
}

/** Where a rule comes from, or who recorded it and when, on one meta line. */
function RuleMeta({ rule, status }: { rule: ReaderRule; status: string }) {
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-1 text-[11px] text-muted-foreground">
      {status && <span>{status}</span>}
      {rule.from && (
        <span translate="no" className="truncate">
          {status ? " · " : ""}
          {rule.from}
        </span>
      )}
      {rule.by && (
        <span className="inline-flex items-center gap-1">
          {status || rule.from ? " · " : ""}
          <ActorMark actor={rule.by} name={rule.by} size="sm" decorative />
          <span translate="no">{rule.by}</span>
        </span>
      )}
      {rule.at && (
        <span>
          {" · "}
          <When iso={rule.at} relative />
        </span>
      )}
    </div>
  );
}
