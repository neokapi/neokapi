import { t } from "@neokapi/i18n-react/runtime";
import { FormattedSourceDisplay, placeholderText, sourceRuns } from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import { ChangedValues, ListDetailPane, Skeleton, directionAttrs } from "@neokapi/ui-primitives";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import { DecisionBar, RecordedBy, shown, type DecisionAction } from "@neokapi/project-screens";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import {
  useDecideSourceProposal,
  useProposalBlock,
  useSourceProposals,
} from "../../hooks/useSourceProposalsApi";
import { ErrorNotice, parseAppError } from "../../errors";
import type {
  BlockInfo,
  ProjectInfo,
  SourceProposal,
  SourceProposalDecision,
} from "../../types/api";
import { proposedSourceRuns } from "../blockAdapter";
import { DocumentName, Fact, Facts, LanguageName, type EntryDetailProps } from "./entryDetail";

export interface SourceDetailProps extends EntryDetailProps {
  project: ProjectInfo;
}

function title({ kind, outdated }: SourceProposal): string {
  switch (outdated) {
    case "changed":
      return t("The text has changed since this was proposed");
    case "written":
      return t("The text already has this wording");
    case "gone":
      return t("The document no longer has this text");
  }
  switch (kind) {
    case "approve":
      return t("Approve this source block?");
    case "mark-dnt":
      return t("Leave this block untranslated?");
    default:
      return t("Change the source text?");
  }
}

type Cell = "before" | "now" | "proposed";

/** The wordings a reader compares to decide p. */
function cellsOf({ kind, outdated }: SourceProposal): Cell[] {
  switch (outdated) {
    case "changed":
      return ["before", "now", "proposed"];
    case "written":
      return ["now"];
    case "gone":
      return ["before", "proposed"];
  }
  return kind === "text-fix" ? ["before", "proposed"] : [];
}

/** A wording of the block's source, with each character a reader would not see as its code. */
const wordingRuns = (block: BlockInfo | undefined, text: string): Run[] =>
  proposedSourceRuns(block, shown(text));

const CELL = "rounded-md border border-border bg-card p-3 text-sm leading-relaxed";

/**
 * One proposal about the source: the wording as it stands beside the wording
 * proposed, in its document. A proposed approval holds one wording. A proposal
 * whose text has moved on can't be approved, and the title says why.
 *
 * It reads and writes the stream of the StreamProvider around it.
 */
export function SourceDetail({
  entry,
  project,
  read,
  onOpenDocument,
  onAnswered,
  gone,
}: SourceDetailProps) {
  const { data: open, error, refetch } = useSourceProposals(project.id);
  const decide = useDecideSourceProposal(project.id);
  const { nameOf } = useUserDisplayNames();
  const p = open?.find((o) => o.id === entry.id);
  const { data: block, isLoading: readingBlock } = useProposalBlock(project.id, p);

  if (error) {
    return (
      <ListDetailPane>
        <ErrorNotice
          error={error}
          title={t("The proposal could not be read")}
          onRetry={() => void refetch()}
        />
      </ListDetailPane>
    );
  }
  if (!open || readingBlock) {
    return (
      <ListDetailPane toolbar={<DecisionBar title={shown(entry.line)} />}>
        <Skeleton className="h-24" />
      </ListDetailPane>
    );
  }
  if (!p) return <>{gone}</>;

  const approval = p.kind === "approve";
  // The proposal keeps the words it was made on. The codes between them are
  // the block's, while it still holds those words.
  const before: Run[] =
    block?.source === p.original_source
      ? wordingRuns(block, placeholderText(sourceRuns(block)))
      : [{ text: shown(p.original_source) }];
  const cells: Record<Cell, { name: string; runs: Run[] } | undefined> = {
    before: { name: p.outdated ? t("Before", "a text as it was") : t("Now"), runs: before },
    now: block && {
      name: t("Now"),
      runs: wordingRuns(block, placeholderText(sourceRuns(block))),
    },
    proposed:
      p.kind === "text-fix"
        ? { name: t("Proposed"), runs: wordingRuns(block, p.proposed_source) }
        : undefined,
  };
  const wordings = cellsOf(p).flatMap((c) => cells[c] ?? []);
  const wording = (runs: Run[]) => (
    <div className={CELL} {...directionAttrs(project.default_source_language)}>
      <FormattedSourceDisplay runs={runs} locale={project.default_source_language} />
    </div>
  );
  const languages = project.target_languages?.length ?? 0;
  const act = (decision: SourceProposalDecision) =>
    decide.mutate(
      {
        proposalId: p.id,
        decision,
        // An approval holds for the wording the reader read.
        sourceRevision: approval ? p.source_revision : undefined,
      },
      {
        onSuccess: () => onAnswered({ outcome: "decided" }),
        onError: async (err) => {
          if (parseAppError(err).status !== 409) return;
          // Another member decided it, or wrote the wording it asks for. The
          // answer says which, and the queue goes on to the next item.
          const { data: still } = await refetch();
          if (still && !still.some((o) => o.id === p.id)) {
            onAnswered({ outcome: "decided", message: parseAppError(err).title });
          }
        },
      },
    );
  const approve: DecisionAction = {
    id: "review-approve",
    label: t("Approve"),
    role: "confirm",
    shortcut: "a",
    describedBy: approval ? undefined : "review-source-reach",
    onAct: () => act("approve"),
  };
  const reject: DecisionAction = {
    id: "review-reject",
    label: t("Reject"),
    role: "refuse",
    shortcut: "r",
    onAct: () => act("reject"),
  };
  const close: DecisionAction = {
    id: "review-close",
    label: t("Close", "a suggestion whose wording the text already has"),
    role: "confirm",
    shortcut: "c",
    onAct: () => act("close"),
  };
  return (
    <ListDetailPane
      data-slot="review-source-proposal"
      data-outdated={p.outdated}
      className="@container *:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={title(p)}
          meta={p.item_name && <DocumentName path={p.item_name} />}
          busy={decide.isPending}
          actions={[
            ...(p.outdated ? [] : [approve]),
            p.outdated === "written" ? close : reject,
            {
              id: "review-later",
              label: t("Later", "answer a suggestion"),
              role: "other",
              shortcut: "l",
              onAct: () => onAnswered({ outcome: "later" }),
            },
          ]}
        />
      }
    >
      {decide.error != null && (
        <ErrorNotice
          error={decide.error}
          title={t("The decision was not recorded")}
          variant="inline"
        />
      )}
      {wordings.length > 0 && (
        <div className="grid gap-4 @xl:grid-cols-2">
          {wordings.map(({ name, runs }) => (
            <section key={name} className="flex min-w-0 flex-col gap-1.5">
              <span className="text-xs text-muted-foreground">{name}</span>
              {wording(runs)}
            </section>
          ))}
        </div>
      )}
      {!p.outdated && <ChangedValues values={p.changed_values} />}
      {approval && !entry.place && wording(before)}
      {!approval && !p.outdated && languages > 0 && (
        <p id="review-source-reach" className="text-sm font-medium">
          {t(
            "{count, plural, one {Approving it drafts the translation again in # language.} other {Approving it drafts the translation again in # languages.}}",
            { count: languages },
          )}
        </p>
      )}
      <Facts>
        {p.rationale && <Fact name="Why">{shown(p.rationale)}</Fact>}
        <Fact name="Proposed by">
          <RecordedBy who={{ kind: "person", name: nameOf(p.finder_user) }} />
        </Fact>
        {p.found_in_locale && (
          <Fact name="Found in">
            <LanguageName locale={p.found_in_locale} />
          </Fact>
        )}
      </Facts>
      {entry.place && p.outdated !== "gone" && (
        <PassageAt
          at={entry.place}
          read={read}
          onOpenDocument={onOpenDocument}
          className="border-t border-border pt-3"
        />
      )}
    </ListDetailPane>
  );
}
