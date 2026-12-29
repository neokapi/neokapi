import { t } from "@neokapi/i18n-react/runtime";
import { FormattedSourceDisplay, placeholderText, sourceRuns } from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import { ChangedValues, ListDetailPane, Skeleton, directionAttrs } from "@neokapi/ui-primitives";
import { PassageAt } from "@neokapi/ui-primitives/passage";
import { DecisionBar, RecordedBy, shown } from "@neokapi/project-screens";
import { useUserDisplayNames } from "../../hooks/useMembersApi";
import {
  useDecideSourceProposal,
  useProposalBlock,
  useSourceProposals,
} from "../../hooks/useSourceProposalsApi";
import { ErrorNotice, parseAppError } from "../../errors";
import type { BlockInfo, ProjectInfo, SourceProposal } from "../../types/api";
import { proposedSourceRuns } from "../blockAdapter";
import { DocumentName, Fact, Facts, LanguageName, type EntryDetailProps } from "./entryDetail";

export interface SourceDetailProps extends EntryDetailProps {
  project: ProjectInfo;
}

function title(kind: SourceProposal["kind"]): string {
  switch (kind) {
    case "approve":
      return t("Approve this source block?");
    case "mark-dnt":
      return t("Leave this block untranslated?");
    default:
      return t("Change the source text?");
  }
}

/** A wording of the block's source, with each character a reader would not see as its code. */
const wordingRuns = (block: BlockInfo | undefined, text: string): Run[] =>
  proposedSourceRuns(block, shown(text));

const CELL = "rounded-md border border-border bg-card p-3 text-sm leading-relaxed";

/**
 * One proposal about the source: the wording as it stands beside the wording
 * proposed, in its document. A proposed approval holds one wording.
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
  const wording = (runs: Run[]) => (
    <div className={CELL} {...directionAttrs(project.default_source_language)}>
      <FormattedSourceDisplay runs={runs} locale={project.default_source_language} />
    </div>
  );
  const languages = project.target_languages?.length ?? 0;
  const act = (decision: "approve" | "reject") =>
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
  return (
    <ListDetailPane
      data-slot="review-source-proposal"
      className="@container *:not-first:max-w-3xl"
      toolbar={
        <DecisionBar
          title={title(p.kind)}
          meta={p.item_name && <DocumentName path={p.item_name} />}
          busy={decide.isPending}
          actions={[
            {
              id: "review-approve",
              label: t("Approve"),
              role: "confirm",
              shortcut: "a",
              describedBy: approval ? undefined : "review-source-reach",
              onAct: () => act("approve"),
            },
            {
              id: "review-reject",
              label: t("Reject"),
              role: "refuse",
              shortcut: "r",
              onAct: () => act("reject"),
            },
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
      {p.kind === "text-fix" && (
        <div className="grid gap-4 @xl:grid-cols-2">
          {[
            { name: t("Now"), runs: before },
            { name: t("Proposed"), runs: wordingRuns(block, p.proposed_source) },
          ].map(({ name, runs }) => (
            <section key={name} className="flex min-w-0 flex-col gap-1.5">
              <span className="text-xs text-muted-foreground">{name}</span>
              {wording(runs)}
            </section>
          ))}
        </div>
      )}
      <ChangedValues values={p.changed_values} />
      {approval && !entry.place && wording(before)}
      {!approval && languages > 0 && (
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
      {entry.place && (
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
