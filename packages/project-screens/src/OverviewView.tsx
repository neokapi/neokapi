// The Overview of a project as a preview shows it: the project's name and when
// kapi last read its files, four counts, the suggestions that wait for a person
// and the content files. Nothing on it is edited in place, and a target the host
// cannot open hides the button that leads there.

import { ChevronRight, Sparkles } from "lucide-react";
import {
  Button,
  EmptyState,
  KindIcon,
  PageContainer,
  PageHeader,
  SectionHeading,
  StatRow,
  When,
  digestKind,
  type StatItem,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { ConflictLine, RuleLine } from "./DigestRule";
import { FilesList } from "./FilesList";
import { OverviewSteps } from "./OverviewSteps";
import { opens, type ScreenNavigation, type ScreenTarget } from "./port";
import type { MapSuggestionRow, OverviewSummary } from "./types";

/** The Decide view's key for a row: its group and its item's id. */
export function decideRowKey(row: MapSuggestionRow): string {
  return `${row.group}:${row.item.id}`;
}

export interface OverviewViewProps extends ScreenNavigation {
  projectName: string;
  summary: OverviewSummary;
}

/** The Overview as it is drawn, from a summary already read. */
export function OverviewView({ projectName, summary, navigate, canNavigate }: OverviewViewProps) {
  const nav: ScreenNavigation = { navigate, canNavigate };
  const decides = opens(nav, { kind: "rules" });
  const onDecide = (row?: string) => navigate(row ? { kind: "rules", row } : { kind: "rules" });
  const connect: ScreenTarget = { kind: "connect-assistant" };
  return (
    <PageContainer width="wide">
      <div data-slot="overview" className="space-y-8">
        <div className="flex flex-col gap-5">
          <PageHeader
            help="overview"
            className="mb-0"
            title={projectName}
            subtitle={<ReadLine summary={summary} />}
            actions={
              summary.awaiting > 0 &&
              decides && (
                <Button size="sm" data-slot="overview-decide" onClick={() => onDecide()}>
                  {t("Decide {count}", "a button: the items awaiting a decision", {
                    count: summary.awaiting,
                  })}
                </Button>
              )
            }
          />
          <div className="flex flex-wrap items-end gap-x-7 gap-y-3">
            <MapCounts summary={summary} nav={nav} />
          </div>
        </div>

        {summary.steps && summary.steps.length > 0 && (
          <OverviewSteps steps={summary.steps} navigate={navigate} canNavigate={canNavigate} />
        )}

        {/* From xl up two lists sit side by side rather than one under the other. */}
        <div className="grid gap-8 xl:grid-cols-2 xl:items-start">
          <section data-slot="overview-suggestions" className="min-w-0 space-y-2">
            <SectionHeading>Suggestions</SectionHeading>
            {summary.suggestions.length === 0 ? (
              <div data-slot="overview-suggestions-empty">
                <EmptyState
                  icon={<Sparkles size={20} className="mx-auto" />}
                  title={t("No suggestions yet.")}
                  action={
                    opens(nav, connect) && (
                      <Button size="sm" variant="outline" onClick={() => navigate(connect)}>
                        Connect an assistant
                      </Button>
                    )
                  }
                />
              </div>
            ) : (
              <ul role="list" className="divide-y divide-border/60 border-y border-border/60">
                {summary.suggestions.map((row) => (
                  <SuggestionRow
                    key={decideRowKey(row)}
                    row={row}
                    onDecide={decides ? onDecide : undefined}
                  />
                ))}
              </ul>
            )}
          </section>

          <section data-slot="overview-files" className="min-w-0 space-y-2">
            <SectionHeading>Files</SectionHeading>
            <FilesList rows={summary.file_rows} navigate={navigate} canNavigate={canNavigate} />
          </section>
        </div>
      </div>
    </PageContainer>
  );
}

/** When kapi last read the project's files, under the title. */
// The files count beside it says how many there are, so the line names a
// number only when kapi read a different number of them (a file no reader
// opens, or a file waiting for the next read).
export function ReadLine({ summary }: { summary: OverviewSummary }) {
  const sameCount = summary.read_files === summary.files;
  if (sameCount && !summary.read_at) return null;
  const when = summary.read_at && <When iso={summary.read_at} relative />;
  if (sameCount) {
    return <span data-slot="overview-read">Last read {when}</span>;
  }
  const read = t(
    "Last read {count, plural, one {# file} other {# files}}",
    "under the project title",
    {
      count: summary.read_files,
    },
  );
  return (
    <span data-slot="overview-read">
      {read}
      {when && <> {when}</>}
    </span>
  );
}

/** The four counts: files, blocks, rules and findings. A count whose place the host does not open is not a link. */
function MapCounts({ summary, nav }: { summary: OverviewSummary; nav: ScreenNavigation }) {
  const findings = summary.findings ?? 0;
  const checked = summary.findings !== null;
  const to = (target: ScreenTarget) =>
    opens(nav, target) ? () => nav.navigate(target) : undefined;
  const items: StatItem[] = [
    {
      id: "files",
      value: summary.files,
      label: t("{count, plural, one {file} other {files}}", "a count on the Overview", {
        count: summary.files,
      }),
    },
    {
      id: "blocks",
      value: summary.blocks,
      label: t("{count, plural, one {block} other {blocks}}", "a count on the Overview", {
        count: summary.blocks,
      }),
      onClick: to({ kind: "blocks" }),
    },
    {
      id: "rules",
      value: summary.rules,
      label: t("{count, plural, one {rule} other {rules}}", "a count on the Overview", {
        count: summary.rules,
      }),
      onClick: to({ kind: "kept" }),
    },
    {
      id: "findings",
      value: findings,
      label: t("{count, plural, one {finding} other {findings}}", "a count on the Overview", {
        count: findings,
      }),
      tone: !checked ? "muted" : findings > 0 ? "warning" : "default",
      hint: !checked ? t("Not checked yet") : undefined,
      onClick: to({ kind: "checks" }),
    },
  ];
  return <StatRow data-slot="overview-counts" items={items} />;
}

/** One item awaiting a decision: its kind, the rule, its evidence, and Decide. */
function SuggestionRow({
  row,
  onDecide,
}: {
  row: MapSuggestionRow;
  onDecide?: (rowKey?: string) => void;
}) {
  const quote = row.item.quote?.quote;
  const body = (
    <>
      <KindIcon kind={digestKind(row.item)} />
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm">
          {row.conflict ? <ConflictLine conflict={row.conflict} /> : <RuleLine item={row.item} />}
        </div>
        <EvidenceMeta quote={quote} blocks={row.blocks} files={row.files} />
      </div>
    </>
  );
  // The row is the control: a person decides an item by opening it, so a
  // Decide button on every row repeats what the header's button already says.
  return (
    <li data-slot="overview-suggestion" data-id={row.item.id} data-group={row.group}>
      {onDecide ? (
        <button
          type="button"
          data-slot="overview-suggestion-decide"
          onClick={() => onDecide(decideRowKey(row))}
          className="flex min-h-11 w-full items-center gap-3 rounded-md py-1.5 text-left hover:bg-accent/50 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
        >
          {body}
          <ChevronRight size={14} className="shrink-0 text-muted-foreground" aria-hidden />
        </button>
      ) : (
        <div className="flex min-h-11 items-center gap-3 py-1.5">{body}</div>
      )}
    </li>
  );
}

/** The evidence on one meta line: the words it was seen in, and where. */
function EvidenceMeta({ quote, blocks, files }: { quote?: string; blocks: number; files: number }) {
  if (!quote && blocks === 0 && files === 0) return null;
  const facts: string[] = [];
  if (blocks > 0) {
    facts.push(
      t("{count, plural, one {# block} other {# blocks}}", "evidence on an Overview row", {
        count: blocks,
      }),
    );
  }
  if (files > 0) {
    facts.push(
      t("{count, plural, one {# file} other {# files}}", "evidence on an Overview row", {
        count: files,
      }),
    );
  }
  return (
    <div className="flex min-w-0 items-baseline gap-1 text-[11px] text-muted-foreground">
      {quote && (
        <q data-slot="overview-suggestion-quote" className="min-w-0 truncate">
          {quote}
        </q>
      )}
      {facts.length > 0 && (
        <span className="shrink-0 tabular-nums">
          {quote ? " · " : ""}
          {facts.join(" · ")}
        </span>
      )}
    </div>
  );
}
