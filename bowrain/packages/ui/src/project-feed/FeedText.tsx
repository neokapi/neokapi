// A text somebody worked on, as a feed card quotes it: its source, and its
// translation as their work left it with what they changed marked. Each takes at
// most two lines, and the change is on them however long the text is.
import { diffRuns, type DiffSpan, type FeedText as Text } from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { CodeMark, RunText, cn, directionAttrs } from "@neokapi/ui-primitives";

/** How many characters stand before the first change, for the reader to know where they are. */
const LEAD = 40;

/** The length a span takes in the line, near enough to cut by. */
const lengthOf = ({ token }: DiffSpan) => (token.kind === "text" ? token.text.length : 4);

/** The spans from a little before the first change on, and whether any were left out. */
export function fromFirstChange(spans: DiffSpan[]): { shown: DiffSpan[]; cut: boolean } {
  const first = spans.findIndex((s) => s.op !== "same");
  let from = Math.max(0, first);
  for (let room = LEAD; from > 0; from--) {
    room -= lengthOf(spans[from - 1]);
    if (room < 0) break;
  }
  // The space the cut leaves at the start says nothing.
  const at = spans[from]?.token;
  if (from > 0 && at?.kind === "text" && !at.text.trim()) from++;
  return { shown: spans.slice(from), cut: from > 0 };
}

const MARK: Record<DiffSpan["op"], string | undefined> = {
  same: undefined,
  add: "bg-success/20 no-underline rounded-xs",
  del: "bg-destructive/10 text-muted-foreground rounded-xs",
};

function Span({ span }: { span: DiffSpan }) {
  const { op, token } = span;
  const drawn = token.kind === "text" ? token.text : <CodeMark display={token.display} />;
  if (op === "same") return <>{drawn}</>;
  const Tag = op === "add" ? "ins" : "del";
  return <Tag className={MARK[op]}>{drawn}</Tag>;
}

function Changed({
  was,
  now,
  locale,
}: {
  was: readonly Run[];
  now: readonly Run[];
  locale: string;
}) {
  const { shown, cut } = fromFirstChange(diffRuns(was, now));
  return (
    <span className="line-clamp-2 whitespace-pre-line" translate="no" {...directionAttrs(locale)}>
      {cut && "… "}
      {shown.map((span, i) => (
        <Span key={i} span={span} />
      ))}
    </span>
  );
}

export interface FeedTextProps {
  text: Text;
  className?: string;
}

/** One text of an entry: the source in grey over the translation, or the source alone. */
export function FeedText({ text: { locale, source, text, was }, className }: FeedTextProps) {
  if (!text) {
    return (
      <RunText
        runs={source}
        className={cn("line-clamp-2 text-sm", className)}
        dirAttrs={directionAttrs(locale)}
      />
    );
  }
  return (
    <span className={cn("block space-y-0.5 text-sm", className)}>
      <RunText runs={source} className="line-clamp-1 text-[13px] text-muted-foreground" />
      {was ? (
        <Changed was={was} now={text} locale={locale} />
      ) : (
        <RunText runs={text} className="line-clamp-2" dirAttrs={directionAttrs(locale)} />
      )}
    </span>
  );
}
