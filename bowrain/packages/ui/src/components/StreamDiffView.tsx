// A stream beside its parent: each text and each translation that reads
// differently in the two, by document and in reading order, with what changed
// marked. Each opens its place in the document, in the stream that has it.
import type { ReactElement, ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Badge, Button, LocaleLabel, cn } from "@neokapi/ui-primitives";
import type { PassageAddress } from "@neokapi/contract-types";
import { FeedText } from "../project-feed/FeedText";
import type { StreamChange, StreamDiffResult } from "../types/api";

export interface StreamDiffLinkProps {
  className?: string;
  "data-slot"?: string;
  children: ReactNode;
}

export interface StreamDiffViewProps {
  diff: StreamDiffResult;
  /** The language the documents are written in. */
  sourceLocale: string;
  /** Draws the link to a place in the stream that has it. */
  link: (place: PassageAddress, stream: string, props: StreamDiffLinkProps) => ReactElement;
  /** Reads the next part of a long comparison. */
  onMore: () => void;
}

const ROW = "relative grid grid-cols-[minmax(0,1fr)_auto] items-start gap-3 px-3 py-2";
const OPEN = cn(
  "block min-w-0 outline-none after:absolute after:inset-0 hover:after:bg-foreground/5",
  "focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset",
);

/** The changes of each document, in the order they come. */
function byDocument(changes: StreamChange[]): [string, StreamChange[]][] {
  const documents: [string, StreamChange[]][] = [];
  for (const change of changes) {
    const last = documents[documents.length - 1];
    if (last?.[0] === change.place.doc) last[1].push(change);
    else documents.push([change.place.doc, [change]]);
  }
  return documents;
}

export function StreamDiffView({ diff, sourceLocale, link, onMore }: StreamDiffViewProps) {
  const { stream_name: stream, parent_name: parent, added, modified, removed, changes } = diff;
  const total = added + modified + removed;
  if (total === 0) {
    return (
      <p className="py-6 text-center text-sm text-muted-foreground">
        {t("{stream} has the same content as {parent}.", { stream, parent })}
      </p>
    );
  }

  const onlyIn = (name: string) => t("Only in {stream}", { stream: name });
  const counts: [number, string][] = [
    [modified, t("Different")],
    [added, onlyIn(stream)],
    [removed, onlyIn(parent)],
  ];
  return (
    <div className="flex min-h-0 flex-col gap-3" data-slot="stream-diff">
      <dl className="flex flex-wrap gap-x-5 gap-y-1 text-sm">
        {counts.map(([count, label]) => (
          <div key={label} className="flex flex-row-reverse items-baseline gap-1.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="font-semibold tabular-nums">{t("{count, number}", { count })}</dd>
          </div>
        ))}
      </dl>
      <div className="min-h-0 space-y-4 overflow-y-auto">
        {byDocument(changes).map(([doc, texts]) => (
          <section key={doc} aria-label={doc}>
            <h3 className="mb-1 truncate text-xs font-medium text-muted-foreground" translate="no">
              {doc}
            </h3>
            <ul className="divide-y divide-border/50 rounded-lg border border-border/50">
              {texts.map(({ change_type, place, locale, source, text, was }) => (
                <li key={`${place.block}/${locale ?? ""}`} className={ROW}>
                  {link(place, change_type === "removed" ? parent : stream, {
                    className: OPEN,
                    "data-slot": "stream-diff-text",
                    children: (
                      <FeedText text={{ locale: locale ?? sourceLocale, source, text, was }} />
                    ),
                  })}
                  <span className="flex flex-col items-end gap-1 text-xs text-muted-foreground">
                    <LocaleLabel locale={locale ?? sourceLocale} compact />
                    {change_type !== "modified" && (
                      <Badge variant="outline">
                        {onlyIn(change_type === "added" ? stream : parent)}
                      </Badge>
                    )}
                  </span>
                </li>
              ))}
            </ul>
          </section>
        ))}
        {changes.length < total && (
          <Button
            variant="ghost"
            size="sm"
            className="w-full text-muted-foreground"
            onClick={onMore}
          >
            {t("Show {count, number} more", { count: total - changes.length })}
          </Button>
        )}
      </div>
    </div>
  );
}
