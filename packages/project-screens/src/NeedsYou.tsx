// What needs the reader: the first block of Home, in every app. The rows are
// the kinds of the review queue, each with how many wait and a link that opens
// Review on them, so the numbers add up to the one beside Review in the menu.
// Under them stands work that is paused until the reader does something, which
// has no number of its own.
//
// NeedsYouFrame and NeedsYouRow draw the same block for a host that counts by
// something else, such as one row per project.
//
// The host reads the counts and draws the links.

import { Children, type ReactElement, type ReactNode } from "react";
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
import { NeedsYouShape } from "./shapes";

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
  /** The first look at the project runs, so the counts can still grow. */
  looking?: boolean;
  paused?: readonly PausedWork[];
  /** Draws a link to Review, narrowed to a kind and a language. */
  link: (to: QueueFilter, props: NeedsYouLinkProps) => ReactElement;
}

/** The most languages a row counts apart. */
const LANGUAGES = 5;

const formatCount = (n: number) => new Intl.NumberFormat(uiLocaleTag()).format(n);

/** What waits, beside its number. */
export function waitingLabel(kind: QueueKind, count: number): string {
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
/** For the control that covers its row. */
export const NEEDS_YOU_COVER =
  "outline-none after:absolute after:inset-0 hover:after:bg-foreground/5 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset";

export interface NeedsYouFrameProps {
  /** What waits in all rows, drawn when there is more than one. */
  total?: number;
  /** The rows. None says that nothing waits. */
  children: ReactNode;
}

/** The heading, and the rows as one card. */
export function NeedsYouFrame({ total, children }: NeedsYouFrameProps): ReactElement {
  const rows = Children.toArray(children);
  return (
    <section data-slot="needs-you" className="space-y-2">
      <SectionHeading count={total === undefined ? undefined : formatCount(total)}>
        {t("Needs you")}
      </SectionHeading>
      {rows.length === 0 ? (
        <EmptyState title={t("Nothing waits for you")} />
      ) : (
        <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 overflow-hidden rounded-xl border bg-card text-sm">
          {rows}
        </ul>
      )}
    </section>
  );
}

/** One row: how many wait and what they are, and the way to them. */
export function NeedsYouRow({
  count,
  children,
  ...data
}: {
  count: number;
  /** What waits, as a control that covers the row (NEEDS_YOU_COVER). */
  children: ReactNode;
  [data: `data-${string}`]: string;
}) {
  return (
    <li className={ROW} data-slot="needs-you-row" {...data}>
      <span className={cn(LEAD, "text-base font-semibold tabular-nums")}>{formatCount(count)}</span>
      <span className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">{children}</span>
      <span aria-hidden className="justify-self-end text-xs font-medium text-primary">
        {t("Review")}
      </span>
    </li>
  );
}

/** Work that stands still, which has no number. */
export function NeedsYouPaused({ title, detail, action }: Omit<PausedWork, "id">) {
  return (
    <li className={ROW} data-slot="needs-you-paused">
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
  );
}

/** The first look at a project, in the place of what it finds. */
export function LookingAtFiles() {
  return (
    <p
      role="status"
      data-slot="looking"
      className="flex min-h-12 items-center gap-2.5 text-sm text-muted-foreground"
    >
      <LoadingSpinner size="sm" />
      {t("Looking through your files")}
    </p>
  );
}

export function NeedsYou({
  counts,
  error,
  looking = false,
  paused = [],
  link,
}: NeedsYouProps): ReactElement {
  if (error || !counts) {
    return (
      <section data-slot="needs-you" className="space-y-2">
        <SectionHeading>{t("Needs you")}</SectionHeading>
        {error ? (
          <ErrorNotice error={error} title={t("What waits for you could not be read")} />
        ) : (
          <NeedsYouShape />
        )}
      </section>
    );
  }
  const waiting = QUEUE_KINDS.flatMap((kind) =>
    counts.kinds.filter((k) => k.kind === kind && k.waiting > 0),
  );
  if (looking && waiting.length === 0 && paused.length === 0) {
    return (
      <section data-slot="needs-you" className="space-y-2">
        <SectionHeading>{t("Needs you")}</SectionHeading>
        <LookingAtFiles />
      </section>
    );
  }
  return (
    // One row says the number itself.
    <NeedsYouFrame total={waiting.length > 1 ? queueTotal(counts) : undefined}>
      {waiting.map(({ kind, waiting: count }) => (
        <NeedsYouRow key={kind} count={count} data-kind={kind}>
          {link({ kind }, { className: NEEDS_YOU_COVER, children: waitingLabel(kind, count) })}
          {kind === "translation" && <Languages languages={counts.languages} link={link} />}
        </NeedsYouRow>
      ))}
      {paused.map(({ id, ...work }) => (
        <NeedsYouPaused key={id} {...work} />
      ))}
    </NeedsYouFrame>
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
