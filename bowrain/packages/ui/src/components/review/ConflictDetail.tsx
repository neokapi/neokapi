import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { FormattedSourceDisplay } from "@neokapi/editor";
import { flattenRuns } from "@neokapi/kapi-format";
import { ListDetailPane, When, cn, directionAttrs } from "@neokapi/ui-primitives";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import {
  DecisionBar,
  ownerLine,
  RecordedBy,
  type DecisionAction,
  type QueueConflict,
} from "@neokapi/project-screens";
import { conflictRefusal, useDecideConflict } from "../../hooks/useConflictsApi";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import { ErrorNotice } from "../../errors";
import type { ConflictAnswer, ProjectInfo } from "../../types/api";
import { sourceEdition, withEdits } from "../blockAdapter";
import { EditionForm } from "../EditionForm";
import { DocumentName, Fact, Facts, HiddenIn, type EntryDetailProps } from "./entryDetail";
import { versions, type Version } from "./textDifference";
import { usePlace } from "./usePlace";

export interface ConflictDetailProps extends EntryDetailProps {
  project: ProjectInfo;
}

/** The server's text as the editor opens on it. It offers the codes of the file's text too. */
function editionOf({ server_runs, pushed_runs = [], revision }: QueueConflict) {
  const server = sourceEdition(server_runs, revision);
  const { codes } = sourceEdition(pushed_runs);
  return { ...server, codes: { ...server.codes, ...codes, ...server.codes } };
}

/**
 * One source text that a push and Bowrain disagree about: the text of each,
 * with what differs marked, in its document. The reader keeps one of them or
 * writes another. A text the file no longer has is kept or removed.
 *
 * It reads and writes the stream of the StreamProvider around it.
 */
export function ConflictDetail({
  entry,
  project,
  read,
  onOpenDocument,
  onAnswered,
  gone,
}: ConflictDetailProps) {
  const decide = useDecideConflict(project.id);
  const { nameOf } = useUserDisplayNames();
  const given = entry.conflict;
  // A refused answer says how the conflict reads now, or that it is settled.
  // That holds until the queue says something newer.
  const [refused, setRefused] = useState<{ of?: string; now?: QueueConflict }>();
  const now = refused && refused.of === given?.revision ? refused.now : given;
  // The conflict as it was when the reader began to write. The text they write
  // is kept with it, whatever becomes of the conflict.
  const [opened, setOpened] = useState<QueueConflict>();
  const [typed, setTyped] = useState("");
  const conflict = now ?? opened;
  const editing = !!opened && conflict?.field === "source";

  const firstRead = useRef<string>(undefined);
  firstRead.current ??= given?.revision;
  const settled = editing && !now;
  const changed = !!now && now.revision !== firstRead.current;
  const failed = decide.error != null && !conflictRefusal(decide.error);

  const [server, pushed] = useMemo(() => {
    const runs = conflict?.server_runs ?? [];
    // A text the file no longer has differs from none.
    return versions(runs, conflict?.field === "removed" ? runs : (conflict?.pushed_runs ?? []));
  }, [conflict]);
  const edition = useMemo(() => opened && editionOf(opened), [opened]);
  const { readPlace, placeRead, onPlaceRead, owner } = usePlace(read, conflict?.revision ?? "");

  // What the server said stands above what is read, and the editor opens below it.
  const notes = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (settled || changed || failed) notes.current?.scrollIntoView?.({ block: "nearest" });
  }, [settled, changed, failed]);
  const editor = useRef<HTMLElement>(null);
  useEffect(() => {
    if (editing) editor.current?.scrollIntoView?.({ block: "nearest" });
  }, [editing]);

  if (!conflict) return <>{gone}</>;

  const answer = async (a: ConflictAnswer) => {
    try {
      await decide.mutateAsync({ conflictId: entry.id, answer: a });
    } catch (error) {
      const refusal = conflictRefusal(error);
      if (!refusal) return;
      const ended = "ended" in refusal;
      setRefused({ of: given?.revision, now: ended ? undefined : refusal.now.conflict });
      if (!ended || a.answer === "text") return;
      onAnswered({ outcome: "decided", message: t("This was settled already.") });
      return;
    }
    onAnswered({ outcome: "decided" });
  };
  const shown = conflict.revision;
  const languages = project.target_languages?.length ?? 0;
  const again =
    languages > 0
      ? t(
          "{count, plural, one {Drafts its translation again in # language.} other {Drafts its translations again in # languages.}}",
          { count: languages },
        )
      : undefined;
  const keepsFile = t("Your file keeps its text.");
  const removed = conflict.field === "removed";
  const actions: DecisionAction[] = removed
    ? [
        {
          id: "review-keep-server",
          label: t("Keep it in Bowrain"),
          role: "choice",
          shortcut: "b",
          effect: t("Its translations stay too."),
          onAct: () => void answer({ answer: "server", shown }),
        },
        {
          // It takes no key, so that nobody removes a text by one.
          id: "review-remove",
          label: t("Remove it"),
          role: "refuse",
          effect: t("Removes the block and its translations."),
          onAct: () => void answer({ answer: "pushed", shown }),
        },
      ]
    : [
        {
          id: "review-keep-server",
          label: t("Keep Bowrain’s text"),
          role: "choice",
          shortcut: "b",
          effect: keepsFile,
          onAct: () => void answer({ answer: "server", shown }),
        },
        {
          id: "review-take-pushed",
          label: t("Take the file’s text"),
          role: "choice",
          shortcut: "f",
          effect: again ?? t("Replaces Bowrain’s text."),
          onAct: () => void answer({ answer: "pushed", shown }),
        },
        {
          id: "review-edit",
          label: t("Write another"),
          role: "other",
          startsChange: true,
          shortcut: "e",
          onAct: () => {
            setTyped(flattenRuns(conflict.server_runs));
            setOpened(conflict);
          },
        },
      ];
  actions.push({
    id: "review-later",
    label: t("Later", "answer a suggestion"),
    role: "other",
    shortcut: "l",
    onAct: () => onAnswered({ outcome: "later" }),
  });

  const locale = project.default_source_language;
  const who = conflict.tool
    ? ({ kind: "tool", name: conflict.tool } as const)
    : conflict.by &&
      ({ kind: "person", name: conflict.by.name || nameOf(conflict.by.id) } as const);
  return (
    <ListDetailPane
      data-slot="review-conflict"
      data-editing={editing || undefined}
      className="@container *:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={
            removed
              ? t("The file no longer has this block")
              : t("The block was changed in Bowrain and in the file")
          }
          meta={entry.place && <DocumentName path={entry.place.doc} />}
          busy={decide.isPending}
          keyboard={!editing}
          actions={editing ? [] : actions}
        />
      }
    >
      <div ref={notes} className="flex scroll-mt-32 flex-col gap-2 empty:hidden">
        {failed && (
          <ErrorNotice
            error={decide.error}
            title={t("The decision was not recorded")}
            variant="inline"
          />
        )}
        {settled ? (
          <Note>{t("This was settled already. Your text is not saved.")}</Note>
        ) : (
          changed && (
            <Note>
              {t("A block changed after you opened this. You see the blocks as they are now.")}
            </Note>
          )
        )}
      </div>
      {removed ? (
        (!entry.place || placeRead === "failed") && (
          <TextCell slot="review-server-text" version={server} locale={locale} />
        )
      ) : (
        <div className="grid gap-4 @xl:grid-cols-2">
          <Side name={t("In Bowrain")}>
            <TextCell slot="review-server-text" version={server} locale={locale} />
          </Side>
          <Side name={t("In the file")}>
            <TextCell slot="review-pushed-text" version={pushed} locale={locale} />
          </Side>
        </div>
      )}
      {editing && edition && (
        <section
          ref={editor}
          aria-label={t("Your text")}
          className="flex scroll-mt-32 flex-col gap-1.5"
        >
          <span className="text-xs text-muted-foreground">{t("Your text")}</span>
          <div
            className="rounded-md border border-primary/40 bg-card p-2"
            data-slot="review-editor"
          >
            <EditionForm
              content={edition}
              locale={locale}
              onChange={(edits) =>
                setTyped(
                  flattenRuns(withEdits(opened.server_runs, opened.pushed_runs ?? [], edits)),
                )
              }
              onSave={(edits) =>
                answer({
                  answer: "text",
                  runs: withEdits(opened.server_runs, opened.pushed_runs ?? [], edits),
                  shown,
                })
              }
              onCancel={() => {
                setOpened(undefined);
                if (settled) onAnswered({ outcome: "decided" });
              }}
            />
          </div>
          <HiddenIn text={typed} />
          <p className="text-xs text-muted-foreground">
            {keepsFile} {again}
          </p>
        </section>
      )}
      {opened && removed && (
        // The file lost the text while the reader wrote. What they wrote stays
        // to be copied.
        <Side name={t("Your text")}>
          <p
            data-slot="review-typed"
            className="text-sm break-words whitespace-pre-wrap"
            {...directionAttrs(locale)}
          >
            {typed}
          </p>
        </Side>
      )}
      <Facts>
        {owner && owner.kind !== "unread" && <Fact name={t("Original")}>{ownerLine(owner)}</Fact>}
        {who && (
          <Fact name={t("Pushed by")}>
            <RecordedBy who={who} />
          </Fact>
        )}
        {entry.at && (
          <Fact name={t("Waiting since")}>
            <When iso={entry.at} />
          </Fact>
        )}
      </Facts>
      {entry.place && (
        <PassageAt
          at={entry.place}
          read={readPlace}
          onRead={onPlaceRead}
          // The header names the document.
          titled={false}
          onOpenDocument={onOpenDocument}
          className="border-t border-border pt-3"
        />
      )}
    </ListDetailPane>
  );
}

function Note({ children }: { children: ReactNode }) {
  return (
    <p role="status" data-slot="review-since" className="text-sm font-medium">
      {children}
    </p>
  );
}

/** One of the two texts, under where it is. */
function Side({ name, children }: { name: string; children: ReactNode }) {
  return (
    <section aria-label={name} className="flex min-w-0 flex-col gap-1.5">
      <span className="text-xs text-muted-foreground">{name}</span>
      {children}
    </section>
  );
}

/** A text as its document formats it, with what the other text does not have marked. */
function TextCell({ slot, version, locale }: { slot: string; version: Version; locale: string }) {
  return (
    <div
      data-slot={slot}
      className={cn(
        "rounded-md border border-border bg-card p-3 text-sm leading-relaxed",
        "break-words whitespace-pre-wrap",
      )}
      {...directionAttrs(locale)}
    >
      <FormattedSourceDisplay runs={version.runs} changed={version.changed} locale={locale} />
      {version.details.map((detail) => (
        <span
          key={detail}
          dir="ltr"
          translate="no"
          data-slot="review-detail"
          className="mt-1.5 block text-xs text-primary"
        >
          {detail}
        </span>
      ))}
    </div>
  );
}
