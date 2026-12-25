import type { ReactNode } from "react";
import type {
  ContextCard,
  ContextPlace,
  ContextRemoval,
  ContextTerm,
  ContextWrite,
  RuleWhere,
} from "@neokapi/bowrain-client";
import type { TermStatus } from "@neokapi/concept-ui";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import { ArrowRight } from "lucide-react";
import { Badge, directionAttrs, formatWhen } from "@neokapi/ui-primitives";
import { shown, type WordProposal } from "@neokapi/project-screens";
import { TermStatusChip } from "../../context-hub/concepts/TermStatusChip";
import { Fact, Facts, LanguageName, RuleApplies } from "./entryDetail";

/** What the write does, in the words of the queue's line. */
export function writeInWords(card: ContextCard): WordProposal {
  const [first] = card.writes ?? [];
  const [removed] = card.removed ?? [];
  const { added = 0, changed = 0, removed: gone = 0 } = card.links ?? {};
  return {
    text: first?.terms[0]?.text,
    edit: !!first?.was,
    other_project: first?.other_project,
    more: Math.max((card.write_count ?? 0) - 1, 0),
    removes: removed?.text,
    removes_more: Math.max((card.removed_count ?? 0) - 1, 0),
    links: added + changed + gone,
  };
}

function NewBadge() {
  return (
    <Badge variant="secondary" className="h-4 px-1.5 text-[11px]">
      {t("New", "something that a suggestion adds")}
    </Badge>
  );
}

/**
 * A value as it is now, crossed out, and as it would be. `was` is absent where
 * the whole concept or term is new, and empty where this value is.
 */
function Changed({ was, now, content }: { was?: string; now?: string; content?: boolean }) {
  const old = was !== now ? was : undefined;
  return (
    <span className="min-w-0 break-words" translate={content ? "no" : undefined}>
      {old && <del className="text-muted-foreground">{content ? shown(old) : old}</del>}
      {old && now && " "}
      {now && (content ? shown(now) : now)}
      {now && old === "" && (
        <>
          {" "}
          <NewBadge />
        </>
      )}
    </span>
  );
}

/** What is said of a term beside its status, in the order it is read. */
function details(term: ContextTerm, date: (iso: string) => string): string[] {
  const { valid_from: from, valid_to: until, tags = {} } = term.validity ?? {};
  return [
    ...(term.competitor ? [t("a competitor’s name")] : []),
    ...(term.forms?.length ? [t("also {forms}", { forms: shown(term.forms.join(", ")) })] : []),
    ...(from ? [t("from {date}", { date: date(from) })] : []),
    ...(until ? [t("until {date}", { date: date(until) })] : []),
    ...Object.entries(tags).map(([key, value]) => shown(`${key}: ${value}`)),
  ];
}

/** One term as a suggestion would leave it, beside what it changes of it. */
function TermLine({
  term,
  was,
  mark,
}: {
  term: ContextTerm;
  was?: ContextTerm;
  mark?: "new" | "gone";
}) {
  const { locale } = useNeokapi();
  const date = (iso: string) => formatWhen(iso, { uiLocale: locale, timeStyle: "none" }).text;
  const status = (term.status || "approved") as TermStatus;
  const before = was && ((was.status || "approved") as TermStatus);
  const now = details(term, date);
  const held = was && details(was, date);
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1" {...directionAttrs(term.locale)}>
      <Changed
        content
        was={mark === "gone" ? term.text : undefined}
        now={mark === "gone" ? undefined : term.text}
      />
      {before && before !== status && (
        <>
          <TermStatusChip status={before} />
          <ArrowRight
            role="img"
            aria-label={t("becomes", "a term's status changes")}
            className="size-3 text-muted-foreground rtl:rotate-180"
          />
        </>
      )}
      {mark !== "gone" && <TermStatusChip status={status} />}
      {mark === "new" && <NewBadge />}
      {mark !== "gone" && (
        <span className="contents text-xs text-muted-foreground" translate="no">
          {held
            ?.filter((d) => !now.includes(d))
            .map((d) => (
              <del key={d}>{d}</del>
            ))}
          {now.map((d) => (
            <span key={d} className="inline-flex flex-wrap items-center gap-1">
              {d}
              {held && !held.includes(d) && <NewBadge />}
            </span>
          ))}
        </span>
      )}
    </span>
  );
}

/** The projects by name, with how many more there are, and nothing without a name. */
export function namedProjects({
  projects,
  more_projects: more,
}: Pick<ContextPlace, "projects" | "more_projects">): string | undefined {
  if (!projects?.length) return undefined;
  const names = shown(projects.join(", "));
  return more
    ? t("{names} and {count, plural, one {# other project} other {# other projects}}", {
        names,
        count: more,
      })
    : names;
}

/** Where a concept applies, read from the project the card belongs to. */
function appliesIn(place: ContextPlace): string {
  const names = namedProjects(place);
  if (names) return names;
  switch (place.applies) {
    case "workspace":
      return t("Every project in the workspace");
    case "projects":
      return t("This project and others");
    default:
      return t("This project");
  }
}

/** A mark that a concept carries or does not, as a value that can change. */
function marked(write: ContextWrite | undefined, is: (w: ContextWrite) => unknown, word: string) {
  return write && (is(write) ? word : "");
}

/**
 * What a suggestion would leave of one concept, with what it replaces crossed
 * out: its definition, its terms by language, what its rules do in a check and
 * where it applies. `part` is the part of the project it applies to, where that
 * is not all of it.
 */
function Written({ write, part }: { write: ContextWrite; part?: RuleWhere }) {
  const { was } = write;
  const same = (a: ContextTerm) => (b: ContextTerm) => a.text === b.text && a.locale === b.locale;
  const gone = (was?.terms ?? []).filter((term) => !write.terms.some(same(term)));
  const locales = [...new Set([...write.terms, ...gone].map((term) => term.locale))];
  const untranslated = t("Do not translate");
  const inCheck = (w?: ContextWrite) =>
    w &&
    (w.advisory
      ? t("Reports", "what a rule does in a check")
      : t("Fails", "what a rule does in a check"));
  return (
    <div data-slot="suggested-write" className="flex flex-col gap-1.5">
      <Facts>
        {(write.definition || was?.definition) && (
          <Fact name={t("Definition")}>
            <Changed content was={was && (was.definition ?? "")} now={write.definition ?? ""} />
          </Fact>
        )}
        {locales.map((locale) => (
          <Fact key={locale} name={<LanguageName locale={locale} />}>
            {gone
              .filter((term) => term.locale === locale)
              .map((term) => (
                <TermLine key={term.text} term={term} mark="gone" />
              ))}
            {write.terms
              .filter((term) => term.locale === locale)
              .map((term) => {
                const before = was?.terms.find(same(term));
                const mark = was && !before ? "new" : undefined;
                return <TermLine key={term.text} term={term} was={before} mark={mark} />;
              })}
          </Fact>
        ))}
        {(write.do_not_translate || was?.do_not_translate) && (
          <Fact name={t("Translation")}>
            <Changed
              was={marked(was, (w) => w.do_not_translate, untranslated)}
              now={marked(write, (w) => w.do_not_translate, untranslated)}
            />
          </Fact>
        )}
        {(write.advisory || was?.advisory) && (
          <Fact name={t("In a check")}>
            <Changed was={inCheck(was)} now={inCheck(write)} />
          </Fact>
        )}
        {write.applies && (
          <Fact name={t("Applies in")}>
            {part && write.applies === "project" ? (
              <RuleApplies where={part} />
            ) : (
              <Changed was={was?.applies && appliesIn(was)} now={appliesIn(write)} />
            )}
          </Fact>
        )}
      </Facts>
      {write.more_details && (
        <p className="text-sm text-muted-foreground">
          {was
            ? t("It also changes details that aren’t shown here.")
            : t("It also has details that aren’t shown here.")}
        </p>
      )}
    </div>
  );
}

function MoreTerms({ count, shownHere }: { count?: number; shownHere: number }) {
  const more = (count ?? 0) - shownHere;
  if (more <= 0) return null;
  return (
    <p className="text-sm text-muted-foreground">
      {t("{count, plural, one {# more term} other {# more terms}}", { count: more })}
    </p>
  );
}

/** What is left of a removed term, where that is not nothing in this project alone. */
function leftOf(term: ContextRemoval): string | undefined {
  if (term.stays) return t("Other projects keep it");
  return term.applies && term.applies !== "project" ? appliesIn(term) : undefined;
}

/**
 * Everything that keeping a suggested term would do: each concept it writes,
 * those it removes and how many links between concepts it changes.
 */
export function SuggestedWrites({ card }: { card: ContextCard }): ReactNode {
  const { writes = [], removed = [], links } = card;
  const counts = links && [
    ...(links.added ? [t("{count} added", { count: links.added })] : []),
    ...(links.changed ? [t("{count} changed", { count: links.changed })] : []),
    ...(links.removed ? [t("{count} removed", { count: links.removed })] : []),
  ];
  return (
    <>
      {writes.map((write, i) => (
        <Written key={i} write={write} part={card.where.in} />
      ))}
      <MoreTerms count={card.write_count} shownHere={writes.length} />
      {(removed.length > 0 || !!counts?.length) && (
        <Facts>
          {removed.length > 0 && (
            <Fact name={t("Removes")}>
              <ul className="flex flex-col gap-1">
                {removed.map((term, i) => (
                  <li
                    key={i}
                    className="flex flex-wrap items-baseline gap-x-2"
                    {...directionAttrs(term.locale ?? "")}
                  >
                    <Changed content was={term.text} now="" />
                    {leftOf(term) && (
                      <span className="text-xs text-muted-foreground">{leftOf(term)}</span>
                    )}
                  </li>
                ))}
              </ul>
              <MoreTerms count={card.removed_count} shownHere={removed.length} />
            </Fact>
          )}
          {!!counts?.length && <Fact name={t("Links between terms")}>{counts.join(" · ")}</Fact>}
        </Facts>
      )}
    </>
  );
}
