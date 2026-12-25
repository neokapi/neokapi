// What needs the reader: the first block of Home, in every app. The rows are
// the kinds of the review queue, each with how many wait and a link that opens
// Review on them, so the numbers add up to the one beside Review in the menu.
// Under them stands work that is paused until the reader does something, which
// has no number of its own.
//
// The host reads the counts and draws the links.

import type { ReactElement, ReactNode } from "react";
import { CirclePause } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  EmptyState,
  ErrorNotice,
  LoadingSpinner,
  LocaleLabel,
  SectionHeading,
  cn,
  uiLocaleTag,
} from "@neokapi/ui-primitives";
import {
  QUEUE_KINDS,
  queueTotal,
  type QueueCounts,
  type QueueFilter,
  type QueueKind,
} from "./queue";

/** Work that stands still until the reader does something. */
export interface PausedWork {
  id: string;
  /** What is paused: "AI drafting is paused". */
  title: string;
  /** Why, and where. */
  detail?: ReactNode;
  /** What starts it again. */
  action?: ReactNode;
}

export interface NeedsYouLinkProps {
  className?: string;
  children: ReactNode;
}

export interface NeedsYouProps {
  /** What waits for the reader's decision. Absent while it is read. */
  counts?: QueueCounts;
  /** Why the counts could not be read. */
  error?: unknown;
  paused?: readonly PausedWork[];
  /** Draws a link to Review, narrowed to a kind and a language. */
  link: (to: QueueFilter, props: NeedsYouLinkProps) => ReactElement;
}

/** The most languages a row counts apart. */
const LANGUAGES = 5;

const formatCount = (n: number) => new Intl.NumberFormat(uiLocaleTag()).format(n);

/** What waits, beside its number. */
function waitingLabel(kind: QueueKind, count: number): string {
  switch (kind) {
    case "change":
      return t("{count, plural, one {Change to approve} other {Changes to approve}}", { count });
    case "suggestion":
      return t("{count, plural, one {Suggested rule or term} other {Suggested rules and terms}}", {
        count,
      });
    case "conflict":
      return t("{count, plural, one {Conflict} other {Conflicts}}", { count });
    case "source":
      return t(
        "{count, plural, one {Change to the source text} other {Changes to the source text}}",
        { count },
      );
    case "translation":
      return t("{count, plural, one {Translation} other {Translations}}", { count });
  }
}

const ROW =
  "relative col-span-full grid min-h-12 grid-cols-subgrid items-center border-border/60 px-4 py-2 not-last:border-b";
/** The first column, as wide as the longest number. */
const LEAD = "text-right";
/** The row's own link, which covers it. */
const COVER =
  "outline-none after:absolute after:inset-0 hover:after:bg-foreground/5 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset";

export function NeedsYou({ counts, error, paused = [], link }: NeedsYouProps): ReactElement {
  const waiting = QUEUE_KINDS.flatMap(
    (kind) => counts?.kinds.filter((k) => k.kind === kind && k.waiting > 0) ?? [],
  );
  const total = queueTotal(counts);

  return (
    <section data-slot="needs-you" className="space-y-2">
      {/* One row says the number itself. */}
      <SectionHeading count={waiting.length > 1 ? formatCount(total) : undefined}>
        {t("Needs you")}
      </SectionHeading>
      {error ? (
        <ErrorNotice error={error} title={t("What waits for you could not be read")} />
      ) : !counts ? (
        <LoadingSpinner />
      ) : waiting.length + paused.length === 0 ? (
        <EmptyState title={t("Nothing waits for you")} />
      ) : (
        <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 overflow-hidden rounded-xl border bg-card text-sm">
          {waiting.map(({ kind, waiting: count }) => (
            <li key={kind} className={ROW} data-slot="needs-you-row" data-kind={kind}>
              <span className={cn(LEAD, "text-base font-semibold tabular-nums")}>
                {formatCount(count)}
              </span>
              <span className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
                {link({ kind }, { className: COVER, children: waitingLabel(kind, count) })}
                {kind === "translation" && <Languages languages={counts.languages} link={link} />}
              </span>
              <span aria-hidden className="justify-self-end text-xs font-medium text-primary">
                {t("Review")}
              </span>
            </li>
          ))}
          {paused.map(({ id, title, detail, action }) => (
            <li key={id} className={ROW} data-slot="needs-you-paused">
              <span className={LEAD}>
                <CirclePause className="ml-auto size-4 text-warning-ink" aria-hidden />
              </span>
              <span className="flex min-w-0 flex-wrap items-baseline gap-x-3">
                {title}
                {detail && <span className="text-xs text-muted-foreground">{detail}</span>}
              </span>
              {/* Under the words where the page is narrow, so it takes no width from them. */}
              {action && (
                <span className="col-start-2 pt-1.5 sm:col-start-auto sm:justify-self-end sm:pt-0">
                  {action}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** How many wait in each language, each a link of its own. */
function Languages({
  languages,
  link,
}: Pick<NeedsYouProps, "link"> & { languages: QueueCounts["languages"] }) {
  const waiting = languages.filter((l) => l.waiting > 0).sort((a, b) => b.waiting - a.waiting);
  if (waiting.length === 0) return null;
  const more = waiting.length - LANGUAGES;
  return (
    <span className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground tabular-nums">
      {waiting.slice(0, LANGUAGES).map((l) => (
        <span key={l.locale}>
          {link(
            { kind: "translation", locale: l.locale },
            {
              className:
                "relative z-1 rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring",
              children: (
                <>
                  <LocaleLabel locale={l.locale} compact />
                  {waiting.length > 1 && ` ${formatCount(l.waiting)}`}
                </>
              ),
            },
          )}
        </span>
      ))}
      {more > 0 && <span>+{formatCount(more)}</span>}
    </span>
  );
}
