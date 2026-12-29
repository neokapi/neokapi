// One card of the feed: the avatar of who acted, their name in bold with what
// they did, and what changed: the texts they worked on, the rules they wrote,
// the languages that were drafted. One actor's changes of one kind close
// together are one card that opens to the earlier ones, and their pushes of a day
// are one that opens to each of them. A coverage milestone is a card of its own.
//
// The host draws the links, so that each place has an address of its own: the
// card opens its entry, and a text or a language in it opens that.
import { Fragment, useState, type ReactElement, type ReactNode } from "react";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import {
  CONTEXT_OPERATIONS,
  cardEntry,
  contextChangeLead,
  contextSamples,
  initialsOf,
  paletteIndex,
  reviewedTexts,
  settingChanges,
  statesWordRule,
  targetChanges,
  type FeedActor,
  type FeedCard as Card,
  type FeedEntry,
  type FeedLedShow,
  type FeedSample,
  type FeedText as Text,
} from "@neokapi/bowrain-client";
import { proposalLine, shown } from "@neokapi/project-screens";
import { LocaleLabel, cn } from "@neokapi/ui-primitives";
import { ChevronDown, ChevronUp, GitBranch, Settings, Sparkles } from "../components/icons";
import { changeLines, changeNames, type ChangeLine } from "../components/review/changeLines";
import type { ChangeSetOp } from "../types/brand-graph";
import { FeedText } from "./FeedText";
import {
  PUSH_FACTS,
  actorName,
  authorOf,
  coAuthorLine,
  entrySentence,
  ageText,
  countText,
  languageName,
  pushLine,
  pushSubject,
  suggestedByLine,
} from "./labels";

/** What a link of the feed opens: an entry, or a text, a language or a number of it. */
export interface FeedTarget {
  entry: FeedEntry;
  text?: Text;
  locale?: string;
  /** The texts behind one of the numbers of what the entry led to. */
  show?: FeedLedShow;
}

export interface FeedLinkProps {
  className?: string;
  "data-slot"?: string;
  children: ReactNode;
}

/** Draws a link around `props.children`, or answers null for a target it has no page for. */
export type FeedLinkTo = (to: FeedTarget, props: FeedLinkProps) => ReactElement | null;

// Spelled out in full so Tailwind sees every class.
const PERSON_COLOURS = [
  "bg-prism-1",
  "bg-prism-2",
  "bg-prism-3",
  "bg-prism-4",
  "bg-prism-5",
  "bg-primary",
  "bg-chart-1",
  "bg-chart-3",
];

/** A person's initials in their colour, an agent's spark, a tool's gear. */
export function FeedAvatar({
  actor,
  name,
  size = 40,
}: {
  actor: FeedActor;
  name: string;
  size?: number;
}) {
  const style = { width: size, height: size };
  if (actor.kind === "agent") {
    return (
      <span
        aria-hidden
        style={style}
        className="inline-flex shrink-0 items-center justify-center rounded-xl bg-linear-to-br from-prism-4 to-prism-5 text-white"
      >
        <Sparkles className="size-1/2" />
      </span>
    );
  }
  if (actor.kind === "tool") {
    return (
      <span
        aria-hidden
        style={style}
        className="inline-flex shrink-0 items-center justify-center rounded-full border border-border bg-muted text-muted-foreground"
      >
        <Settings className="size-1/2" />
      </span>
    );
  }
  const colour = PERSON_COLOURS[paletteIndex(actor.id || name, PERSON_COLOURS.length)];
  return (
    <span
      aria-hidden
      style={style}
      className={cn(
        "inline-flex shrink-0 items-center justify-center rounded-full text-sm font-semibold text-white",
        colour,
      )}
    >
      {initialsOf(name)}
    </span>
  );
}

type ChipTone = "neutral" | "added" | "removed" | "accent";

const CHIP_TONES: Record<ChipTone, string> = {
  neutral: "bg-muted text-foreground",
  added: "bg-success/15 text-foreground",
  removed: "bg-destructive/15 text-foreground",
  accent: "bg-primary/10 text-foreground",
};

const CHIP =
  "inline-flex max-w-full items-center gap-1 truncate rounded-full px-2.5 py-0.5 text-[13px] tabular-nums";

function Chip({ children, tone = "neutral" }: { children: ReactNode; tone?: ChipTone }) {
  return <span className={cn(CHIP, CHIP_TONES[tone])}>{children}</span>;
}

/** What lies above the card's own link, which covers the whole card. */
const ABOVE = "relative z-1";

const FOCUS = "outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** A link within a line of small text. */
const INLINE = "rounded-sm underline decoration-border underline-offset-2 hover:decoration-current";

/** A language as a chip, with a count, that opens it where the host has a page for it. */
function LanguageChip({
  entry,
  locale: code,
  count,
  tone,
  link,
}: {
  entry: FeedEntry;
  locale: string;
  count?: number;
  tone?: ChipTone;
  link: FeedLinkTo;
}) {
  const { locale } = useNeokapi();
  const name = languageName(code, locale);
  const children = count === undefined ? name : `${name} ${count}`;
  return (
    link(
      { entry, locale: code },
      {
        className: cn(
          CHIP,
          CHIP_TONES[tone ?? "neutral"],
          ABOVE,
          FOCUS,
          "hover:ring-1 hover:ring-ring",
        ),
        "data-slot": "feed-language",
        children,
      },
    ) ?? <Chip tone={tone}>{children}</Chip>
  );
}

/** How many of each decision, for a review that made several kinds. */
function SplitBar({
  segments,
}: {
  segments: { key: string; value: number; colour: string; label: string }[];
}) {
  const made = segments.filter((s) => s.value > 0);
  if (made.length < 2) return null;
  return (
    <div className="space-y-1.5">
      <div className="flex h-1.5 overflow-hidden rounded-full bg-muted">
        {made.map((s) => (
          <div key={s.key} className={cn("h-full", s.colour)} style={{ flexGrow: s.value }} />
        ))}
      </div>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-[13px] text-muted-foreground tabular-nums">
        {made.map((s) => (
          <span key={s.key} className="inline-flex items-center gap-1.5">
            <span className={cn("size-2 rounded-full", s.colour)} />
            {`${s.label} ${s.value}`}
          </span>
        ))}
      </div>
    </div>
  );
}

function axes(c: Record<string, string> | undefined): string {
  return Object.values(c ?? {}).join(" · ");
}

const ROW = "block rounded-lg bg-muted/50 px-3 py-2 text-left";

/** The texts of an entry, each a link to its place in the document. The rest opens the entry. */
function Texts({ entry, total, link }: { entry: FeedEntry; total: number; link: FeedLinkTo }) {
  const texts = entry.texts ?? [];
  if (texts.length === 0) return null;
  const more = total - texts.length;
  return (
    <div className="space-y-1.5">
      {texts.map((text, i) => {
        const children = <FeedText text={text} />;
        return (
          <div key={i}>
            {link(
              { entry, text },
              {
                className: cn(ROW, ABOVE, FOCUS, "hover:bg-muted"),
                "data-slot": "feed-text",
                children,
              },
            ) ?? <span className={ROW}>{children}</span>}
          </div>
        );
      })}
      {more > 0 && <More count={more} open={(props) => link({ entry }, props)} />}
    </div>
  );
}

/** How many more there are, as a link to them where there is one. */
function More({
  count,
  open,
}: {
  count: number;
  open?: (props: FeedLinkProps) => ReactElement | null;
}) {
  const children = t("and {count, number} more", { count });
  return (
    <p className="text-[13px] text-muted-foreground">
      {open?.({ className: cn(ABOVE, FOCUS, INLINE), "data-slot": "feed-more", children }) ??
        children}
    </p>
  );
}

/** What a rule, a term or a note says, in the words of the queue it is decided in. */
function sampleLine(s: FeedSample): string {
  if (statesWordRule(s)) {
    const said = proposalLine({ text: s.replacement, avoid: s.term });
    if (said) return said;
  }
  return shown(s.term || s.text || "");
}

function Line({ text, locale, detail }: ChangeLine) {
  return (
    <li className="min-w-0">
      <span>{text}</span>
      {locale && (
        <LocaleLabel locale={locale} compact className="ml-1.5 text-xs text-muted-foreground" />
      )}
      {detail && <span className="block truncate text-[13px] text-muted-foreground">{detail}</span>}
    </li>
  );
}

function Lines({ lines, more }: { lines: ChangeLine[]; more?: ReactNode }) {
  return (
    <div className="space-y-1.5">
      <ul className={cn(ROW, "space-y-1 text-sm")} translate="no">
        {lines.map((line, i) => (
          <Line key={i} {...line} />
        ))}
      </ul>
      {more}
    </div>
  );
}

/** The most lines a card says of a change. */
const CARD_LINES = 4;

/** What the change looked like. */
function Preview({ entry, link }: { entry: FeedEntry; link: FeedLinkTo }): ReactNode {
  const { locale } = useNeokapi();
  const c = entry.counts ?? {};
  switch (entry.kind) {
    case "push": {
      const named = pushSubject(entry);
      const chips = [
        entry.stream && entry.stream !== "main" && (
          <Chip key="stream">
            <GitBranch className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <span className="truncate" translate="no">
              {entry.stream}
            </span>
          </Chip>
        ),
        // Several pushes can hold one file, and one text is in one.
        c.files > 0 && !c.pushes && c.blocks !== 1 && (
          <Chip key="files">{countText({ key: "files", n: c.files }, locale)}</Chip>
        ),
        ...PUSH_FACTS.filter((key) => key !== named && c[key] > 0).map((key) => (
          <Chip key={key} tone={key === "files_removed" ? "removed" : undefined}>
            {countText({ key, n: c[key] }, locale)}
          </Chip>
        )),
      ].filter(Boolean);
      return (
        <div className="space-y-2.5 empty:hidden">
          <Texts entry={entry} total={c.pushes ? 0 : (c.blocks ?? 0)} link={link} />
          {chips.length > 0 && <div className="flex flex-wrap gap-1.5">{chips}</div>}
        </div>
      );
    }
    case "convergence_activity": {
      const drafted = (entry.standing ?? []).filter((s) => (s.produced ?? 0) > 0);
      const languages: { locale: string; produced?: number }[] =
        drafted.length > 0 ? drafted : (entry.locales ?? []).map((locale) => ({ locale }));
      // The sentence of a run in one language names it.
      if (!c.produced || languages.length === 0 || entry.locales?.length === 1) return null;
      return (
        <div className="flex flex-wrap gap-1.5">
          {languages.map((s) => (
            <LanguageChip
              key={s.locale}
              entry={entry}
              locale={s.locale}
              count={s.produced}
              link={link}
            />
          ))}
        </div>
      );
    }
    case "review_summary": {
      const approved = (c.approved ?? 0) + (c.bulk_approved ?? 0);
      const segments = [
        {
          key: "approved",
          value: approved,
          colour: "bg-success",
          label: t("Approved", "review split"),
        },
        {
          key: "edited",
          value: c.edited ?? 0,
          colour: "bg-info",
          label: t("Changed", "review split"),
        },
        {
          key: "rejected",
          value: c.rejected ?? 0,
          colour: "bg-destructive",
          label: t("Rejected", "review split"),
        },
        {
          key: "unreviewed",
          value: c.unreviewed ?? 0,
          colour: "bg-warning",
          label: t("Sent back", "review split"),
        },
        {
          key: "source_accepted",
          value: c.source_accepted ?? 0,
          colour: "bg-prism-4",
          label: t("Source accepted", "review split"),
        },
        {
          key: "source_declined",
          value: c.source_declined ?? 0,
          colour: "bg-prism-5",
          label: t("Source declined", "review split"),
        },
      ];
      return (
        <div className="space-y-2.5 empty:hidden">
          <SplitBar segments={segments} />
          <Texts
            entry={entry}
            total={reviewedTexts(
              entry,
              segments.reduce((sum, s) => sum + s.value, 0),
            )}
            link={link}
          />
        </div>
      );
    }
    case "recipe_change": {
      const { added, removed } = targetChanges(entry);
      const collections = entry.diff?.collections ?? [];
      const settings = settingChanges(entry);
      if (added.length + removed.length + collections.length + settings.length === 0) return null;
      return (
        <div className="flex flex-wrap gap-1.5">
          {added.map((l) => (
            <Chip key={`+${l}`} tone="added">
              {`+ ${languageName(l, locale)}`}
            </Chip>
          ))}
          {removed.map((l) => (
            <Chip key={`-${l}`} tone="removed">
              {`− ${languageName(l, locale)}`}
            </Chip>
          ))}
          {collections.map((col) => (
            <Chip key={`c-${col.name}`}>
              <span className="truncate" translate="no">
                {col.before && Object.keys(col.before).length > 0
                  ? `${col.name}: ${axes(col.before)} → ${axes(col.after)}`
                  : [col.name, axes(col.after)].filter(Boolean).join(": ")}
              </span>
            </Chip>
          ))}
          {settings.map((s) => (
            <Chip key={`s-${s.name}`}>
              <span className="truncate" translate="no">
                {s.name}: {s.after || "–"}
              </span>
            </Chip>
          ))}
        </div>
      );
    }
    case "context_change": {
      const { samples, more } = contextSamples(entry);
      const waits = contextChangeLead(entry)?.waiting ?? 0;
      const waiting = waits > 0 && <Chip>{countText({ key: "propose", n: waits }, locale)}</Chip>;
      const unsaid = more + Math.max(0, samples.length - CARD_LINES);
      if (samples.length === 0) {
        const kinds = Object.entries(c).filter(
          ([k, n]) => !CONTEXT_OPERATIONS.includes(k) && n > 0,
        );
        // The sentence counts the items of one kind.
        if (kinds.length < 2 && !waiting) return null;
        return (
          <div className="flex flex-wrap gap-1.5">
            {kinds.length > 1 &&
              kinds.map(([k, n]) => <Chip key={k}>{countText({ key: k, n }, locale)}</Chip>)}
            {waiting}
          </div>
        );
      }
      return (
        <Lines
          lines={samples.slice(0, CARD_LINES).map((s) => ({
            text: sampleLine(s),
            detail: samples.length === 1 ? entry.note : undefined,
          }))}
          more={
            (unsaid > 0 || waiting) && (
              <div className="flex items-center gap-3">
                {unsaid > 0 && <More count={unsaid} />}
                {waiting}
              </div>
            )
          }
        />
      );
    }
    case "change_set": {
      if (!entry.change) return null;
      const ops = entry.change.ops as ChangeSetOp[];
      const nameOf = changeNames({ ops, concept_names: entry.change.concept_names });
      const lines = ops.flatMap((op) => changeLines(op, nameOf));
      if (lines.length === 0) return null;
      return (
        <Lines
          lines={lines.slice(0, CARD_LINES)}
          more={
            (entry.change.more || lines.length > CARD_LINES) && (
              <p className="text-[13px] text-muted-foreground">{t("And more")}</p>
            )
          }
        />
      );
    }
    default:
      return null;
  }
}

/** What a decision about the terms or the voice led to. Each number opens its texts. */
function LedTo({ entry, link }: { entry: FeedEntry; link: FeedLinkTo }) {
  const { checked, drafted = 0, waiting = 0, uncounted } = entry.led_to!;
  const parts: [FeedLedShow, number, string][] = [
    [
      "checked",
      checked,
      t("{count, plural, one {# block checked} other {# blocks checked}}", { count: checked }),
    ],
    ["drafted", drafted, t("{count, number} drafted again", { count: drafted })],
    [
      "waiting",
      waiting,
      t("{count, plural, one {# waits for you} other {# wait for you}}", { count: waiting }),
    ],
  ];
  return (
    <p data-slot="feed-led-to" className="text-[13px] text-muted-foreground tabular-nums">
      {uncounted && t("Checked with later changes")}
      {parts
        .filter(([, n]) => n > 0)
        .map(([show, , children], i) => (
          <Fragment key={show}>
            {i > 0 && ", "}
            {link(
              { entry, show },
              {
                className: cn(ABOVE, FOCUS, INLINE),
                children,
              },
            ) ?? children}
          </Fragment>
        ))}
    </p>
  );
}

const CARD = "relative w-full rounded-2xl border border-border bg-card shadow-sm";

/** The card's own link, which covers it: a press anywhere opens the entry. */
const COVER = cn(
  "outline-none after:absolute after:inset-0 after:rounded-2xl",
  "hover:after:ring-1 hover:after:ring-border focus-visible:after:ring-2 focus-visible:after:ring-ring",
);

function Age({ at }: { at: string }) {
  const { locale } = useNeokapi();
  return (
    <time dateTime={at} title={new Date(at).toLocaleString(locale || undefined)}>
      {ageText(at, locale)}
    </time>
  );
}

/** Where an entry happened, for a list that holds several projects. */
function Where({ entry, named }: { entry: FeedEntry; named: boolean }) {
  if (entry.project) return named && <span translate="no">{entry.project.name}</span>;
  return t("Whole workspace");
}

/** The facts under a sentence, with a dot between them. */
function Meta({ children }: { children: ReactNode[] }) {
  const facts = children.filter(Boolean);
  return (
    <p className="mt-0.5 text-[13px] text-muted-foreground">
      {facts.map((fact, i) => (
        <span key={i}>
          {i > 0 && " · "}
          {fact}
        </span>
      ))}
    </p>
  );
}

function MilestoneCard({
  entry,
  showProject,
  link,
}: {
  entry: FeedEntry;
  showProject: boolean;
  link: FeedLinkTo;
}) {
  const { locale } = useNeokapi();
  const percent = entry.counts.percent ?? 0;
  const code = entry.locales?.[0];
  const said = entrySentence(entry, locale);
  return (
    <article data-slot="feed-card" data-kind={entry.kind} className={cn(CARD, "overflow-hidden")}>
      <div className="h-1.5 bg-linear-to-r from-prism-1 via-prism-3 to-prism-5" />
      <div className="flex items-center gap-4 p-4">
        <span className="text-3xl font-bold tabular-nums" aria-hidden>
          {percent}%
        </span>
        <div className="min-w-0 flex-1">
          <p className="text-[15px] leading-5">
            {(code &&
              link(
                { entry, locale: code },
                { className: COVER, "data-slot": "feed-open", children: said },
              )) ||
              said}
          </p>
          <Meta>
            {[
              (showProject || !entry.project) && (
                <Where key="p" entry={entry} named={showProject} />
              ),
              <Age key="t" at={entry.at} />,
            ]}
          </Meta>
        </div>
      </div>
    </article>
  );
}

const noLink: FeedLinkTo = () => null;

export interface FeedCardProps {
  card: Card;
  /** Names the project of each entry, in a feed of several. */
  showProject?: boolean;
  /** Draws the links. Without it the card opens nothing. */
  link?: FeedLinkTo;
}

export function FeedCard({ card, showProject = false, link = noLink }: FeedCardProps) {
  const { locale } = useNeokapi();
  const [expanded, setExpanded] = useState(false);
  const lead = card.entries[0];
  if (lead.kind === "coverage_milestone") {
    return <MilestoneCard entry={lead} showProject={showProject} link={link} />;
  }
  const entry = cardEntry(card);
  const name = actorName(entry);
  const earlier = card.entries.slice(1);
  // The pushes of a day are one card about all of them, which opens to each.
  const pushes = entry.kind === "push" && earlier.length > 0;
  // One step of a change set put it into effect.
  const decision = card.entries.find((e) => e.led_to);
  // Other members may have suggested the earlier ones.
  const byline =
    coAuthorLine(entry) ?? (earlier.length > 0 ? undefined : suggestedByLine(entry, locale));
  // The card says what a change does, so its name would repeat it.
  const said = entrySentence(
    entry.change ? { ...entry, name: undefined } : entry,
    locale,
    <span className="font-semibold" translate="no">
      {name}
    </span>,
  );

  return (
    <article data-slot="feed-card" data-kind={entry.kind} className={cn(CARD, "p-4")}>
      <div className="flex gap-3">
        <FeedAvatar actor={authorOf(entry)} name={name} size={36} />
        <div className="min-w-0 flex-1 space-y-2.5">
          <div>
            <p className="text-[15px] leading-5 text-foreground">
              {(!pushes &&
                link({ entry }, { className: COVER, "data-slot": "feed-open", children: said })) ||
                said}
            </p>
            <Meta>
              {[
                (showProject || !entry.project) && (
                  <Where key="p" entry={entry} named={showProject} />
                ),
                byline,
                <Age key="t" at={entry.at} />,
              ]}
            </Meta>
          </div>
          <Preview entry={entry} link={link} />
          {decision && <LedTo entry={decision} link={link} />}
          {earlier.length > 0 && (
            <div className={pushes ? undefined : ABOVE}>
              {expanded && (
                <ul className={cn(ABOVE, "mb-2 space-y-1.5 border-t border-border pt-2.5 text-sm")}>
                  {(pushes ? card.entries : earlier).map((e) => {
                    const said = pushes ? pushLine(e, locale) : entrySentence(e, locale);
                    return (
                      <li key={e.id} className="flex items-baseline gap-3">
                        <span className="min-w-0 flex-1">
                          {link(
                            { entry: e },
                            {
                              className: cn("rounded-sm hover:underline", FOCUS),
                              "data-slot": "feed-earlier",
                              children: said,
                            },
                          ) ?? said}
                        </span>
                        <span className="shrink-0 text-[13px] text-muted-foreground">
                          <Age at={e.at} />
                        </span>
                      </li>
                    );
                  })}
                </ul>
              )}
              <button
                type="button"
                data-slot="feed-card-expand"
                aria-expanded={expanded}
                className={cn(
                  "inline-flex items-center gap-1 rounded-sm text-[13px] font-medium text-muted-foreground hover:text-foreground",
                  pushes ? COVER : FOCUS,
                )}
                onClick={() => setExpanded((v) => !v)}
              >
                {expanded
                  ? t("Show less")
                  : pushes
                    ? t("Show each push")
                    : t("{count, plural, one {# earlier} other {# earlier}}", {
                        count: earlier.length,
                      })}
                {expanded ? (
                  <ChevronUp className="size-3.5" />
                ) : (
                  <ChevronDown className="size-3.5" />
                )}
              </button>
            </div>
          )}
        </div>
      </div>
    </article>
  );
}
