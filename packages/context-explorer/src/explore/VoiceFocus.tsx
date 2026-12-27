// A voice profile's page (Apache-2.0): the places it governs, its rules split
// into those that fail a check and those that only report, the findings in
// the files it governs, the revisions recorded for it, and the open
// suggestions seen in its content.

import type { ReactNode } from "react";
import { Badge, When, cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { CircleAlert, FileText, History, Lightbulb, Ruler, User } from "lucide-react";
import type { NavItem, NeighboursAnswer, RelationSubject, Shelf } from "../types";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";
import { lastSegment, shelfOf } from "./model";

export interface VoiceFocusProps {
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
}

/** Whether a rule's match fails a check; the others only report. */
export function ruleFails(item: Pick<NavItem, "status">): boolean {
  return item.status === "fails";
}

/** The rules shelf: the rules that fail a check first, then those that only report. */
function Rules({ shelf }: { shelf: Shelf }) {
  const fails = shelf.items.filter(ruleFails);
  const reports = shelf.items.filter((i) => !ruleFails(i));
  const group = (title: string, items: NavItem[], failing: boolean) =>
    items.length > 0 && (
      <div className="flex flex-col gap-1" data-testid="rule-group" data-fails={failing}>
        <h4 className="flex items-baseline gap-1.5 px-1 text-[11px] font-medium text-muted-foreground">
          {title}
          <span className="tabular-nums">{items.length}</span>
        </h4>
        <ul className="-mx-1 flex flex-col">
          {items.map((item) => (
            <li
              key={item.ref.id}
              className="flex min-w-0 items-start gap-2.5 rounded-md px-2 py-1.5"
              data-testid="voice-rule"
            >
              <Ruler
                className={cn(
                  "mt-0.5 size-4 shrink-0",
                  failing ? "text-destructive" : "text-muted-foreground",
                )}
                aria-hidden
              />
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="truncate text-sm" title={item.ref.label || item.ref.id}>
                  {item.ref.label || item.ref.id}
                </span>
                {(item.text || item.kind) && (
                  <span className="truncate text-[11px] text-muted-foreground" translate="no">
                    {[item.text, item.kind].filter(Boolean).join(" · ")}
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
      </div>
    );
  return (
    <ShelfCard shelf={shelf} subject="voice" onOpen={() => {}}>
      {shelf.items.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">
          {shelf.note || t("This voice profile contains no rules.")}
        </p>
      ) : (
        <div className="flex flex-col gap-2">
          {group(t("Fails a check"), fails, true)}
          {group(t("Reports only"), reports, false)}
          {shelf.total > shelf.items.length && (
            <p className="px-1 text-[11px] text-muted-foreground">
              {t("{count} more rules", { count: shelf.total - shelf.items.length })}
            </p>
          )}
        </div>
      )}
    </ShelfCard>
  );
}

/** The findings shelf: the governed files with findings, most first. */
function Findings({ shelf, onOpen }: { shelf: Shelf; onOpen: (ref: RelationSubject) => void }) {
  return (
    <ShelfCard shelf={shelf} subject="voice" onOpen={onOpen}>
      {shelf.items.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">
          {shelf.note || t("No findings in the files it governs.")}
        </p>
      ) : (
        <ul className="-mx-1 flex flex-col">
          {shelf.items.map((item) => (
            <li key={item.ref.id}>
              <button
                type="button"
                onClick={() => onOpen({ kind: "document", id: item.ref.id })}
                className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-2 text-left hover:bg-muted"
                data-testid="voice-finding"
              >
                <FileText className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-sm" title={item.ref.id}>
                    {lastSegment(item.ref.id)}
                  </span>
                  <span className="truncate text-[11px] text-muted-foreground tabular-nums">
                    {[
                      item.collection,
                      t("{count, plural, one {# finding} other {# findings}}", {
                        count: item.weight ?? 0,
                      }),
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                </span>
                {item.status === "fails" && (
                  <Badge variant="outline" className="shrink-0 font-normal text-destructive">
                    <CircleAlert className="size-3" aria-hidden />
                    {t("Fails")}
                  </Badge>
                )}
              </button>
            </li>
          ))}
        </ul>
      )}
      {shelf.items.length > 0 && shelf.note && (
        <p className="px-1 text-[11px] text-muted-foreground">{shelf.note}</p>
      )}
    </ShelfCard>
  );
}

/** A shelf of context operations: a voice's revisions, or the suggestions in its content. */
function Operations({
  shelf,
  onOpen,
  emptyText,
}: {
  shelf: Shelf;
  onOpen: (ref: RelationSubject) => void;
  emptyText: string;
}) {
  const Mark = shelf.relation === "suggestions" ? Lightbulb : History;
  return (
    <ShelfCard shelf={shelf} subject="voice" onOpen={onOpen}>
      {shelf.items.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">{shelf.note || emptyText}</p>
      ) : (
        <ul className="-mx-1 flex flex-col" data-testid={`voice-${shelf.relation}`}>
          {shelf.items.map((item) => {
            const body = (
              <>
                <Mark className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-sm" title={item.text || item.ref.label}>
                    {item.text || item.ref.label || item.ref.id}
                  </span>
                  <span className="flex min-w-0 items-center gap-1 truncate text-[11px] text-muted-foreground">
                    {item.actor && (
                      <>
                        <User className="size-3 shrink-0" aria-hidden />
                        <span className="truncate">{item.actor}</span>
                      </>
                    )}
                    {item.at && (
                      <>
                        {item.actor && " · "}
                        <When iso={item.at} relative />
                      </>
                    )}
                    {item.document && (
                      <>
                        {" · "}
                        <span className="truncate" title={item.document}>
                          {lastSegment(item.document)}
                        </span>
                      </>
                    )}
                  </span>
                </span>
                {item.status && (
                  <Badge variant="outline" className="shrink-0 font-normal" translate="no">
                    {item.status}
                  </Badge>
                )}
              </>
            );
            return (
              <li key={item.ref.id}>
                {item.document ? (
                  <button
                    type="button"
                    onClick={() => onOpen({ kind: "document", id: item.document! })}
                    className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-2 text-left hover:bg-muted"
                  >
                    {body}
                  </button>
                ) : (
                  <div className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-2">
                    {body}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {shelf.items.length > 0 && shelf.note && (
        <p className="px-1 text-[11px] text-muted-foreground">{shelf.note}</p>
      )}
    </ShelfCard>
  );
}

export function VoiceFocus({ answer, onOpen, pager, actions }: VoiceFocusProps) {
  const subject = answer.subject;
  const governs = shelfOf(answer.shelves, "governs");
  const rules = shelfOf(answer.shelves, "rules");
  const findings = shelfOf(answer.shelves, "findings");
  const revisions = shelfOf(answer.shelves, "revisions");
  const suggestions = shelfOf(answer.shelves, "suggestions");
  const failing = rules?.items.filter(ruleFails).length ?? 0;
  const stats = [
    { id: "blocks", value: subject.weight ?? 0, label: t("blocks") },
    governs && { id: "places", value: governs.total, label: t("places") },
    rules && { id: "rules", value: rules.total, label: t("rules") },
    rules && failing > 0 && { id: "failing", value: failing, label: t("fail a check") },
    findings && { id: "findings", value: findings.total, label: t("findings") },
  ].filter((s): s is { id: string; value: number; label: string } => Boolean(s));
  const known = new Set(["governs", "rules", "findings", "revisions", "suggestions"]);

  return (
    <div className="flex flex-col gap-4" data-testid="voice-focus">
      <NodeCard subject={subject} stats={stats} actions={actions} />
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        {governs && (
          <ShelfCard
            shelf={governs}
            subject="voice"
            onOpen={onOpen}
            loadMore={pager?.("governs")}
            emptyText={t("This voice profile governs no place yet.")}
          />
        )}
        {rules && <Rules shelf={rules} />}
        {findings && <Findings shelf={findings} onOpen={onOpen} />}
        {suggestions && (
          <Operations
            shelf={suggestions}
            onOpen={onOpen}
            emptyText={t("No open suggestions in the content it governs.")}
          />
        )}
        {revisions && (
          <Operations
            shelf={revisions}
            onOpen={onOpen}
            emptyText={t("No revisions recorded for this voice profile.")}
          />
        )}
        {answer.shelves
          .filter((s) => !known.has(s.relation))
          .map((shelf) => (
            <ShelfCard
              key={shelf.relation}
              shelf={shelf}
              subject="voice"
              onOpen={onOpen}
              loadMore={pager?.(shelf.relation)}
            />
          ))}
      </div>
    </div>
  );
}
