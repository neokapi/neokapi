import type { ReactNode } from "react";
import type { PassageAddress } from "@neokapi/contract-types";
import { LocaleLabel } from "@neokapi/ui-primitives";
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
