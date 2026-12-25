import type { ReactNode } from "react";
import type { PassageAddress } from "@neokapi/contract-types";
import type { RuleWhere, RuleWhereGroup } from "@neokapi/bowrain-client";
import { LocaleLabel, formatList } from "@neokapi/ui-primitives";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { shown, type QueueEntry } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { useLocales } from "../../hooks/useLocales";

/** What became of the item on screen, as the pane that decides it tells the queue. */
export interface Answered {
  /**
   * `decided` leaves the queue. `moved` still waits, for its next step. `later`
   * is put aside, with nothing recorded.
   */
  outcome: "decided" | "moved" | "later";
  /** What was recorded, where that is not what the act's own name says. */
  message?: string;
}

/** What every pane that decides an item of the review queue is given. */
export interface EntryDetailProps {
  entry: QueueEntry;
  /** Reads the documents of the item's project. */
  read: PassageRead;
  onOpenDocument?: (at: PassageAddress) => void;
  onAnswered: (answer: Answered) => void;
  /** Opens a change of the workspace, as one that an act here filed. */
  onOpenChange?: (changeId: string) => void;
  /** What to show when the item no longer waits. */
  gone: ReactNode;
}

/** The project an item is in, which the panes of a project's items need. */
export interface ProjectEntryProps extends EntryDetailProps {
  projectId: string;
  stream: string;
}

/** A path by its last segment, with the whole of it on hover. */
export function DocumentName({ path }: { path: string }) {
  return (
    <span className="truncate" title={path} translate="no">
      {path.split("/").pop() || path}
    </span>
  );
}

/** A language by its name. */
export function LanguageName({ locale }: { locale: string }) {
  const { getDisplayName } = useLocales();
  return <LocaleLabel locale={locale} displayName={getDisplayName(locale)} />;
}

/** Why an item has no document to be read in, in one line. */
export function NoPlace({ children }: { children: ReactNode }) {
  return (
    <p data-slot="review-no-place" className="text-sm text-muted-foreground">
      {children}
    </p>
  );
}

/**
 * The text of a field with its hidden characters written as codes, where it
 * holds any: the field shows them as nothing, or shows the others out of order.
 */
export function HiddenIn({ text }: { text: string }) {
  const said = shown(text);
  if (said === text) return null;
  return (
    <p data-slot="review-hidden" className="text-xs break-words text-muted-foreground">
      {t("With its hidden characters: {text}", { text: said })}
    </p>
  );
}

/** One collection a rule applies to, or the files of it that it does. */
function groupInWords({ name, files = [], more_files: more = 0 }: RuleWhereGroup): string {
  const root = name === ".";
  if (files.length === 0) return root ? t("The project’s root folder") : shown(name);
  const group = root ? t("the project’s root folder", "after the files in it") : shown(name);
  const names = files.map(shown);
  return more > 0
    ? t("{files} and {count, plural, one {# more file} other {# more files}} in {name}", {
        files: names.join(", "),
        count: more,
        name: group,
      })
    : t("{files} in {name}", "files in a collection", { files: formatList(names), name: group });
}

/** The part of the project a rule applies to, one collection a line. */
export function RuleApplies({ where }: { where: RuleWhere }) {
  switch (where.kind) {
    case "workspace":
      return t("Every project in the workspace");
    case "nowhere":
      return t("No file of this project");
    case "part":
      return (
        <ul className="flex flex-col gap-1">
          {(where.groups ?? []).map((group) => (
            <li key={group.name}>{groupInWords(group)}</li>
          ))}
        </ul>
      );
    default:
      return t("This project");
  }
}

/** The facts about an item, each a name and a value. */
export function Facts({ children }: { children: ReactNode }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">{children}</dl>
  );
}

export function Fact({ name, children }: { name: ReactNode; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{name}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  );
}
