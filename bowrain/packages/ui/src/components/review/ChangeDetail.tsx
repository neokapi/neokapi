import { useMemo, useState } from "react";
import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Label,
  ListDetailPane,
  LoadingSpinner,
  Skeleton,
  Textarea,
} from "@neokapi/ui-primitives";
import { PassagePlaces, type PassageRead } from "@neokapi/ui-primitives/passage";
import { DecisionBar, shown, type DecisionAction } from "@neokapi/project-screens";
import { changeSetStatusLabel, formatRelative } from "../../context-hub/shell/atoms";
import { ApiError, ErrorNotice } from "../../errors";
import {
  useAbandonChangeset,
  useApproveChangeset,
  useChangeset,
  useMeasureChangesetBlastRadius,
  useMergeChangeset,
  useRejectChangeset,
  useRemoveChangesetOp,
  useSubmitChangeset,
} from "../../hooks/useChangesetsApi";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import type {
  AffectedPlace,
  ChangeSetDetail,
  ChangeSetImpact,
  ChangeSetSplit,
  ImpactSummary,
  OpConflict,
} from "../../types/brand-graph";
import { Trash2 } from "../icons";
import { changeSetLines, changeNames, releaseDigests } from "./changeLines";
import { namedProjects } from "./SuggestedWrite";
import { approvesAlone } from "./TermDetail";
import { Fact, Facts, LanguageName, NoPlace, type EntryDetailProps } from "./entryDetail";

export interface ChangeDetailProps extends Omit<EntryDetailProps, "read" | "onOpenDocument"> {
  /** Reads the documents of a project. The same function for the same project. */
  readIn: (projectId: string, stream: string) => PassageRead;
  onOpenDocumentIn?: (projectId: string, stream: string, at: PassageAddress) => void;
  /** The change does not wait for the reader, who can still read it. */
  readOnly?: boolean;
}

/** The edits an apply was refused over, by the server's 409. */
function conflictsOf(error: unknown): OpConflict[] {
  const found = error instanceof ApiError ? error.details?.conflicts : undefined;
  return Array.isArray(found) ? (found as OpConflict[]) : [];
}

/** Asks the author of a change that nobody approves whole to send a part of it separately. */
function howToSplit({ terms, more_terms: more }: ChangeSetSplit): string {
  if (terms.length === 0) {
    return t(
      "Another member can approve some of these edits, but not the whole change. Send those edits separately.",
    );
  }
  const names = terms.map((term) => `“${shown(term)}”`).join(", ");
  return more
    ? t(
        "Another member can approve the edits of {names} and {count, plural, one {# other term} other {# other terms}}, but not the whole change. Send those edits separately.",
        { names, count: more },
      )
    : t(
        "Another member can approve the edits of {names}, but not the whole change. Send those edits separately.",
        { names },
      );
}

/** Who approves or rejects a change that waits for it. */
function whoApproves({ approval, solo_review: alone }: ChangeSetDetail, own: boolean): string {
  if (alone) return approvesAlone();
  const projects = approval && namedProjects(approval);
  if (own) {
    return projects
      ? t("You wrote this, so another member who manages these terms in {projects} approves it.", {
          projects,
        })
      : t("You wrote this, so another member approves it.");
  }
  return projects
    ? t("A member who manages these terms in {projects} decides this.", { projects })
    : t("Another member decides it.");
}

/**
 * One change to the terms: what it does, the texts it affects in their
 * documents, and what reviewers said. Approving it and applying it are two
 * acts, because they take two permissions.
 */
export function ChangeDetail(props: ChangeDetailProps) {
  const { entry, gone } = props;
  const { data: change, error, refetch } = useChangeset(entry.id);

  if (error instanceof ApiError && error.status === 404) return <>{gone}</>;
  if (error instanceof ApiError && error.status === 403) {
    return (
      <ListDetailPane
        toolbar={<DecisionBar title={<span translate="no">{shown(entry.line)}</span>} />}
      >
        <NoPlace>
          {t("You can see that this waits. Reading it takes access to the whole workspace.")}
        </NoPlace>
      </ListDetailPane>
    );
  }
  if (error) {
    return (
      <ListDetailPane
        toolbar={<DecisionBar title={<span translate="no">{shown(entry.line)}</span>} />}
      >
        <ErrorNotice
          error={error}
          title={t("The change could not be read")}
          onRetry={() => void refetch()}
        />
      </ListDetailPane>
    );
  }
  if (!change) {
    return (
      <ListDetailPane
        toolbar={<DecisionBar title={<span translate="no">{shown(entry.line)}</span>} />}
      >
        <Skeleton className="h-40" />
      </ListDetailPane>
    );
  }
  return <ChangePane key={change.id} {...props} change={change} />;
}

function ChangePane({
  change,
  entry,
  readIn,
  onOpenDocumentIn,
  onAnswered,
  onOpenChange,
  readOnly = false,
}: ChangeDetailProps & { change: ChangeSetDetail }) {
  const { nameOf } = useUserDisplayNames();
  const submit = useSubmitChangeset(change.id);
  const approve = useApproveChangeset(change.id);
  const reject = useRejectChangeset(change.id);
  const apply = useMergeChangeset(change.id);
  const discard = useAbandonChangeset(change.id);
  const [comment, setComment] = useState("");
  const { status } = change;
  const own = !!entry.own && status === "in_review";
  const decides = !own && change.approval?.may !== false;
  const busy = [submit, approve, reject, apply, discard].some((m) => m.isPending);
  const failure = submit.error ?? approve.error ?? reject.error ?? discard.error;
  const conflicts = apply.data?.conflicts ?? conflictsOf(apply.error);
  const verdict = comment.trim() ? { comment: comment.trim() } : undefined;
  const digests = releaseDigests(change.ops);
  // Sending it puts it in force: its author decides it alone.
  const alone = change.solo_review && change.ops.every((op) => op.created_by === change.created_by);

  const discarding: DecisionAction[] = change.may_withdraw
    ? [
        {
          id: "review-discard",
          label: own ? t("Withdraw", "take a change back") : t("Discard", "drop a change"),
          role: "refuse",
          onAct: () =>
            discard.mutate(undefined, { onSuccess: () => onAnswered({ outcome: "decided" }) }),
        },
      ]
    : [];
  // The same change stays open for its next step, so of the steps only the
  // approval has a key. A second press of it neither approves a draft that was
  // just sent nor puts an approved change in force.
  const actions: DecisionAction[] = [
    {
      id: "review-later",
      label: t("Later", "answer a suggestion"),
      role: "other",
      shortcut: "l",
      onAct: () => onAnswered({ outcome: "later" }),
    },
  ];
  if (status === "draft") {
    actions.push(...discarding, {
      id: "review-submit",
      label: alone ? t("Apply", "put a change in force") : t("Send for review"),
      role: "confirm",
      disabled: change.ops.length === 0,
      title: change.ops.length === 0 ? t("This draft changes nothing yet.") : undefined,
      onAct: () =>
        submit.mutate(undefined, {
          onSuccess: (sent) =>
            onAnswered({ outcome: sent.status === "merged" ? "decided" : "moved" }),
        }),
    });
  } else if (own) {
    actions.push(...discarding);
  } else if (status === "in_review" && decides) {
    actions.push(
      {
        id: "review-reject",
        label: t("Reject"),
        role: "refuse",
        shortcut: "r",
        onAct: () =>
          reject.mutate(verdict, {
            onSuccess: () =>
              onAnswered({ outcome: "decided", message: t("Sent back to its author.") }),
          }),
      },
      {
        id: "review-approve",
        label: t("Approve"),
        role: "confirm",
        shortcut: "a",
        onAct: () =>
          approve.mutate(digests.length > 0 ? { ...verdict, shown: digests } : verdict, {
            onSuccess: () => onAnswered({ outcome: "moved" }),
          }),
      },
    );
  } else if (status === "approved") {
    actions.push(...discarding, {
      id: "review-apply",
      label: t("Apply", "put a change in force"),
      role: "confirm",
      onAct: () =>
        apply.mutate(undefined, {
          onSuccess: (res) => {
            if (!res.conflicts?.length) onAnswered({ outcome: "decided" });
          },
        }),
    });
  }
  const waits = ["draft", "in_review", "approved"].includes(status);

  return (
    <ListDetailPane
      data-slot="review-change"
      data-state-of-change={status}
      className="*:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={<span translate="no">{shown(change.name)}</span>}
          meta={
            <>
              <span>{changeSetStatusLabel(status)}</span>
              <span aria-hidden>·</span>
              <span translate="no">{nameOf(change.created_by)}</span>
              <span aria-hidden>·</span>
              <span>
                {formatRelative(change.merged_at ?? change.submitted_at ?? change.created_at)}
              </span>
            </>
          }
          busy={busy}
          actions={waits && !readOnly ? actions : []}
        />
      }
    >
      {change.description && (
        <p className="text-sm text-muted-foreground" translate="no">
          {shown(change.description)}
        </p>
      )}
      {status === "superseded" && change.superseded_by && onOpenChange && (
        <Button
          size="sm"
          variant="outline"
          className="self-start"
          onClick={() => onOpenChange(change.superseded_by ?? "")}
        >
          Open the newer change
        </Button>
      )}
      {change.split ? (
        <p className="text-sm text-muted-foreground">{howToSplit(change.split)}</p>
      ) : (
        ((status === "in_review" && (readOnly || !decides || change.solo_review)) ||
          (status === "draft" && !readOnly && alone)) && (
          <p className="text-sm text-muted-foreground">{whoApproves(change, own)}</p>
        )
      )}
      {readOnly && (status === "draft" || status === "approved") && (
        <p className="text-sm text-muted-foreground">
          {status === "draft"
            ? t("Its author sends it for review when it is ready.")
            : t("Another member applies it.")}
        </p>
      )}
      {failure != null && (
        <ErrorNotice error={failure} title={t("The decision was not recorded")} variant="inline" />
      )}
      {conflicts.length > 0 ? (
        <Conflicts conflicts={conflicts} change={change} />
      ) : (
        apply.error != null && (
          <ErrorNotice
            error={apply.error}
            title={t("The change was not applied")}
            variant="inline"
          />
        )
      )}
      <WhatItDoes change={change} editable={status === "draft" && !readOnly} />
      <WhatItAffects change={change} readIn={readIn} onOpenDocumentIn={onOpenDocumentIn} />
      <Reviews change={change} />
      {status === "in_review" && decides && !readOnly && (
        <div className="flex max-w-xl flex-col gap-1.5">
          <Label htmlFor="review-change-comment">Comment for the author</Label>
          <Textarea
            id="review-change-comment"
            rows={2}
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
        </div>
      )}
    </ListDetailPane>
  );
}

/** What the change does to the terms, one line each. */
function WhatItDoes({ change, editable }: { change: ChangeSetDetail; editable: boolean }) {
  const remove = useRemoveChangesetOp(change.id);
  const nameOf = useMemo(() => changeNames(change), [change]);
  return (
    <section aria-labelledby="review-change-does" className="flex flex-col gap-2">
      <h3 id="review-change-does" className="text-sm font-medium">
        What it changes
      </h3>
      {change.ops.length === 0 && (
        <p className="text-sm text-muted-foreground">Nothing yet. Add an edit from a term.</p>
      )}
      {remove.error != null && (
        <ErrorNotice error={remove.error} title={t("The edit was not removed")} variant="inline" />
      )}
      <ul className="divide-y divide-border rounded-md border border-border empty:hidden">
        {changeSetLines(change.ops, nameOf).flatMap(({ op, lines }) =>
          lines.map((line, i) => (
            <li
              key={`${op.seq}.${i}`}
              data-slot="review-change-line"
              className="flex min-h-9 items-center gap-3 px-3 py-1.5 text-sm"
            >
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="break-words">{shown(line.text)}</span>
                {line.detail && (
                  <span className="text-xs break-words text-muted-foreground" translate="no">
                    {shown(line.detail)}
                  </span>
                )}
              </span>
              {line.locale && (
                <span className="shrink-0 text-xs text-muted-foreground">
                  <LanguageName locale={line.locale} />
                </span>
              )}
              {editable && i === 0 && (
                <Button
                  size="icon-sm"
                  variant="ghost"
                  disabled={remove.isPending}
                  aria-label={t("Remove this edit: {edit}", { edit: shown(line.text) })}
                  onClick={() => remove.mutate(op.seq)}
                >
                  <Trash2 aria-hidden />
                </Button>
              )}
            </li>
          )),
        )}
      </ul>
    </section>
  );
}

/** The affected texts of a fresh look-up, as the change's own list holds them. */
function placesOf(impact: ChangeSetImpact): AffectedPlace[] {
  const names = new Map((impact.projects ?? []).map((p) => [p.project_id, p.project_name]));
  return (impact.samples ?? []).map((s) => ({
    project: s.project_id,
    project_name: names.get(s.project_id) ?? "",
    stream: s.stream,
    place: s.place,
  }));
}

/** The totals of a look-up, or the ones stored when the change was sent for review. */
interface Totals extends Pick<ImpactSummary, "affected_blocks" | "partial"> {
  projects: number;
  /** Texts whose own wording has to change. */
  rewrite: number;
  /** Approved translations that are reviewed again. */
  again: number;
}

function totalsOf(change: ChangeSetDetail, impact?: ChangeSetImpact): Totals | undefined {
  if (impact) {
    const { reach } = impact;
    return {
      affected_blocks: impact.affected_blocks,
      partial: impact.partial,
      projects: impact.projects?.length ?? 0,
      rewrite: reach?.transform.blocks ?? 0,
      again: (reach?.annotate.approved ?? 0) + (reach?.transform.approved ?? 0),
    };
  }
  const s = change.impact_summary;
  return (
    s && {
      affected_blocks: s.affected_blocks,
      partial: s.partial,
      projects: s.projects,
      rewrite: s.reach?.transform_blocks ?? 0,
      again: (s.reach?.annotate_approved ?? 0) + (s.reach?.transform_approved ?? 0),
    }
  );
}

/** How much text the change affects, and the first of it in its documents. */
function WhatItAffects({
  change,
  readIn,
  onOpenDocumentIn,
}: Pick<ChangeDetailProps, "readIn" | "onOpenDocumentIn"> & { change: ChangeSetDetail }) {
  const look = useMeasureChangesetBlastRadius(change.id);
  const totals = totalsOf(change, look.data);
  const places = look.data ? placesOf(look.data) : (change.affected ?? []);
  const groups = useMemo(() => {
    const by = new Map<string, AffectedPlace[]>();
    for (const p of places) {
      const key = JSON.stringify([p.project, p.stream]);
      by.set(key, [...(by.get(key) ?? []), p]);
    }
    return [...by.entries()];
  }, [places]);
  if (["merged", "abandoned", "superseded"].includes(change.status)) return null;

  const title = t("Where it applies");
  // One project's texts stand under the title itself. With several projects
  // each has a heading of its own.
  const one = groups.length === 1 && (totals?.projects ?? 1) <= 1 ? groups[0][1] : undefined;
  const more: { name: string; count: string }[] = [];
  if (totals && totals.affected_blocks > 0) {
    const all = totals.partial
      ? t("At least {count, number}", { count: totals.affected_blocks })
      : t("{count, number}", "how many blocks", { count: totals.affected_blocks });
    // The places say how many they are, where the count is known in full.
    if (!one || totals.partial) more.push({ name: t("Blocks"), count: all });
    if (totals.projects > 1) {
      more.push({
        name: t("Projects"),
        count: t("{count, number}", "how many projects", { count: totals.projects }),
      });
    }
    if (totals.rewrite > 0) {
      more.push({
        name: t("To write again"),
        count: t("{count, number}", "how many blocks", { count: totals.rewrite }),
      });
    }
    if (totals.again > 0) {
      more.push({
        name: t("Translations to review again"),
        count: t("{count, number}", "how many blocks", { count: totals.again }),
      });
    }
  }
  return (
    <section
      {...(one ? { "aria-label": title } : { "aria-labelledby": "review-change-affects" })}
      className="flex flex-col gap-2"
    >
      {!one && (
        <h3 id="review-change-affects" className="text-sm font-medium">
          {title}
        </h3>
      )}
      {totals?.affected_blocks === 0 && (
        <NoPlace>
          {totals.partial
            ? t("No block it affects is in the part of the workspace that was searched.")
            : t("It affects no block that is in the workspace now.")}
        </NoPlace>
      )}
      {groups.map(([key, of]) => (
        <ProjectPlaces
          key={key}
          of={of}
          label={
            one
              ? title
              : t("In {project}", "the blocks of one project", { project: of[0].project_name })
          }
          total={one && !totals?.partial ? totals?.affected_blocks : undefined}
          readIn={readIn}
          onOpenDocumentIn={onOpenDocumentIn}
        />
      ))}
      {more.length > 0 && (
        <Facts>
          {more.map((fact) => (
            <Fact key={fact.name} name={fact.name}>
              {fact.count}
            </Fact>
          ))}
        </Facts>
      )}
      {look.error != null && (
        <ErrorNotice
          error={look.error}
          title={t("The blocks could not be looked up")}
          variant="inline"
        />
      )}
      {groups.length === 0 && totals?.affected_blocks !== 0 && !look.data && (
        <Button
          size="sm"
          variant="outline"
          className="self-start"
          disabled={look.isPending || change.ops.length === 0}
          onClick={() => look.mutate()}
        >
          {look.isPending && <LoadingSpinner className="size-3.5" />}
          {look.isPending ? t("Looking…") : t("Find the blocks it affects")}
        </Button>
      )}
      {groups.length === 0 && look.data && look.data.affected_blocks > 0 && (
        <NoPlace>{t("The blocks are in projects you can’t open.")}</NoPlace>
      )}
    </section>
  );
}

/** The affected texts of one project, one at a time in its document. */
function ProjectPlaces({
  of,
  label,
  total,
  readIn,
  onOpenDocumentIn,
}: Pick<ChangeDetailProps, "readIn" | "onOpenDocumentIn"> & {
  of: AffectedPlace[];
  label: string;
  /** How many there are in all, where `of` holds only the first of them. */
  total?: number;
}) {
  const { project, stream } = of[0];
  const read = useMemo(() => readIn(project, stream), [readIn, project, stream]);
  return (
    <PassagePlaces
      label={label}
      places={of.map((p) => p.place)}
      total={total}
      read={read}
      showStatus={false}
      onOpenDocument={onOpenDocumentIn ? (at) => onOpenDocumentIn(project, stream, at) : undefined}
    />
  );
}

/** What reviewers said before. */
function Reviews({ change }: { change: ChangeSetDetail }) {
  const { nameOf } = useUserDisplayNames();
  if (change.reviews.length === 0) return null;
  return (
    <section aria-labelledby="review-change-reviews" className="flex flex-col gap-2">
      <h3 id="review-change-reviews" className="text-sm font-medium">
        Reviews
      </h3>
      <ul className="flex flex-col gap-2 text-sm">
        {change.reviews.map((r) => (
          <li key={`${r.reviewer}.${r.created_at}`} className="flex flex-col">
            <span className="flex flex-wrap items-baseline gap-x-2">
              <span className="font-medium" translate="no">
                {nameOf(r.reviewer)}
              </span>
              <span className="text-xs text-muted-foreground">
                {r.verdict === "approve"
                  ? r.basis === "solo_owner"
                    ? t("approved their own change, as the only reviewer")
                    : t("approved it")
                  : t("rejected it")}
                {" · "}
                {formatRelative(r.created_at)}
              </span>
            </span>
            {r.comment && <span translate="no">{r.comment}</span>}
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The terms that moved on after the change was written, so it was not applied. */
function Conflicts({ conflicts, change }: { conflicts: OpConflict[]; change: ChangeSetDetail }) {
  const nameOf = changeNames(change);
  const names = [...new Set(conflicts.map((c) => `“${nameOf(c.concept_id)}”`))];
  return (
    <ErrorNotice
      error={null}
      variant="inline"
      title={t("The change was not applied")}
      hint={t(
        "These terms changed after it was written: {terms}. Discard it and make the edits again.",
        { terms: names.join(", ") },
      )}
    />
  );
}
