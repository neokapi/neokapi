// How a digest item's rule reads: as a sentence, for the detail pane's title
// and a disagreement's sides, or on one line, for a row of the list.

import { t } from "@neokapi/i18n-react/runtime";
import { shown } from "@neokapi/kapi-format";
import type { DigestConflict, DigestItem, DigestTermRule } from "./types";

/** A note's sentence is its text. For a change to a voice, only the sentence names the voice. */
type RuleItem = Pick<DigestItem, "subject" | "sentence">;

/**
 * The rule as a sentence, with the forms set apart from the words around them.
 * The workspace's rules on the home read through it too.
 */
export function RuleSentence({ item }: { item: RuleItem }) {
  const s = item.subject;
  if (s.kind === "term" && s.term && !s.entry) {
    if (!s.term.replacement) {
      const avoid = <Forms rule={s.term} />;
      return <>Avoid {avoid}</>;
    }
    const write = <Form>{s.term.replacement}</Form>;
    if (!s.term.term && !s.term.forms?.length) return <>Write {write}</>;
    const avoid = <Forms rule={s.term} />;
    return (
      <>
        Write {write}, not {avoid}
      </>
    );
  }
  if (s.kind === "memory" && s.memory) {
    return (
      <>
        Translate <Form>{s.memory.source}</Form> into {s.memory.target_locale} as{" "}
        <Form>{s.memory.target}</Form>
      </>
    );
  }
  return <>{shown(item.sentence || s.text || "")}</>;
}

/**
 * The rule on one line: the form to write, then the first form it replaces,
 * struck through and muted. The rest of the forms are in the detail pane.
 */
export function RuleLine({ item }: { item: RuleItem }) {
  const s = item.subject;
  if (s.kind === "term" && s.term && !s.entry) {
    const avoided = s.term.term || s.term.forms?.[0] || "";
    const struck = <Struck>{avoided}</Struck>;
    if (!s.term.replacement) return <span>Avoid {struck}</span>;
    const write = <Form>{s.term.replacement}</Form>;
    return avoided ? (
      <span>
        {write}, not {struck}
      </span>
    ) : (
      <span>Write {write}</span>
    );
  }
  if (s.kind === "memory" && s.memory) {
    const source = <Form>{s.memory.source}</Form>;
    const target = <Form>{s.memory.target}</Form>;
    return (
      <span>
        {source} as {target}
      </span>
    );
  }
  return <span>{shown(item.sentence || s.text || "")}</span>;
}

/** The form each side of a disagreement writes, the way a row and a title say it. */
function sideForm(side: DigestItem): string {
  const term = side.subject.term;
  return term?.replacement || term?.term || side.sentence || side.subject.text || "";
}

/** A disagreement on one line: "sign in or log in". */
export function ConflictLine({ conflict }: { conflict: DigestConflict }) {
  const [first, second] = conflict.sides;
  if (!first) return null;
  if (!second) return <RuleLine item={first} />;
  const a = <Form>{sideForm(first)}</Form>;
  const b = <Form>{sideForm(second)}</Form>;
  return (
    <span>
      {a} or {b}
    </span>
  );
}

/** A disagreement as a question, for the detail pane's title: "sign in or log in?" */
export function ConflictQuestion({ conflict }: { conflict: DigestConflict }) {
  const [first, second] = conflict.sides;
  if (!first) return null;
  if (!second) return <RuleSentence item={first} />;
  const a = <Form>{sideForm(first)}</Form>;
  const b = <Form>{sideForm(second)}</Form>;
  return (
    <span>
      {a} or {b}?
    </span>
  );
}

/** A suggestion theme's name, written here so it is translated with the rest. */
export function themeLabel(theme: string): string {
  switch (theme) {
    case "names":
      return t("Names and spellings");
    case "words":
      return t("Words");
    case "writing":
      return t("How the project writes");
    case "memory":
      return t("Wording in other languages");
  }
  return theme;
}

function Form({ children }: { children: string }) {
  return (
    <span className="font-medium" translate="no">
      {shown(children)}
    </span>
  );
}

function Struck({ children }: { children: string }) {
  return (
    <s className="text-muted-foreground decoration-muted-foreground/60" translate="no">
      {shown(children)}
    </s>
  );
}

/** The forms a rule avoids, struck through, as "a, b / c". */
function Forms({ rule }: { rule: DigestTermRule }) {
  const forms = [rule.term ?? "", ...(rule.forms ?? [])].filter(Boolean);
  return (
    <span translate="no" className="text-muted-foreground">
      {forms.map((f, i) => (
        <span key={f}>
          {i > 0 && (i === forms.length - 1 ? " / " : ", ")}
          <span className="line-through decoration-muted-foreground/50">{shown(f)}</span>
        </span>
      ))}
    </span>
  );
}
