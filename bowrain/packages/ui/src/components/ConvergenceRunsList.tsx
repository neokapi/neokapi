import {
  Badge,
  Button,
  Skeleton,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
} from "@neokapi/ui-primitives";
import {
  isHeldRun,
  type ConvergenceRun,
  type ConvergenceRunState,
  type ConvergenceStream,
} from "../types/api";

const runStateColor: Record<ConvergenceRunState, string> = {
  running: "bg-info/10 text-info dark:bg-info/20 dark:text-info",
  converged: "bg-success/10 text-success dark:bg-success/20 dark:text-success",
  parked: "bg-warning/10 text-warning-ink dark:bg-warning/20",
  canceled: "bg-muted text-muted-foreground",
  failed: "bg-destructive/10 text-destructive dark:bg-destructive/20 dark:text-destructive",
};

// Display labels for the machine run states. The wire value `converged` reads
// as the product's "up to date" and `parked` as "waiting for review"; the rest
// keep their plain casing.
const runStateLabel: Record<ConvergenceRunState, string> = {
  running: "Running",
  converged: "Up to date",
  parked: "Waiting for review",
  canceled: "Canceled",
  failed: "Failed",
};

/** A run parked on a hold reads as held: it waits for no person. */
function stateLabel(run: ConvergenceRun): string {
  if (isHeldRun(run)) return "Held";
  return runStateLabel[run.state] ?? run.state;
}

function triggerLabel(trigger: string): string {
  const labels: Record<string, string> = {
    manual: "Manual",
    cli: "kapi up",
    push: "On push",
    preview: "Preview push",
    upload: "Upload",
    fetch: "Fetch",
    recheck: "Recheck",
    "try-again": "Try again",
    review: "After review",
    drafting: "Drafting turned on",
    "source-change": "Source change",
    hold_released: "Hold released",
    reconcile: "Marked work",
  };
  return labels[trigger] || trigger;
}

// Display labels for a locale's ship verdict; the wire value `parked` reads as
// "waiting for review".
// What a run's failing count covers: translations that fail their checks, in
// the languages the run found fully translated.
const FAILING_SCOPE =
  "Translations that fail their checks, in languages where every text has a translation";

const localeStateLabel: Record<string, string> = {
  shippable: "shippable",
  pending: "pending",
  parked: "waiting for review",
};

/** Compact "3 shippable · 1 waiting for review" summary from a run's locale standing. */
function localeSummary(run: ConvergenceRun): string {
  const locales = run.locales ?? [];
  if (locales.length === 0) return "·";
  const counts: Record<string, number> = {};
  for (const l of locales) counts[l.state] = (counts[l.state] ?? 0) + 1;
  const order = ["shippable", "pending", "parked"];
  const parts = order
    .filter((s) => counts[s])
    .map((s) => `${counts[s]} ${localeStateLabel[s] ?? s}`);
  return parts.length > 0 ? parts.join(" · ") : `${locales.length} locales`;
}

const streamStateLabel: Record<string, string> = {
  working: "Working",
  held: "Held",
  needs_person: "Needs a person",
  behind: "Behind",
  converged: "Up to date",
};

const streamStateColor: Record<string, string> = {
  working: runStateColor.running,
  held: runStateColor.parked,
  needs_person: runStateColor.parked,
  behind: runStateColor.parked,
  converged: runStateColor.converged,
};

const holdReasonLabel: Record<string, string> = {
  ai_unavailable: "AI service unavailable",
  needs_credits: "needs credits",
  quota_exceeded: "AI usage limit reached",
  provider_quota: "AI provider quota used up",
  needs_ai_key: "needs an AI key",
  drafting_off: "drafting off",
  source_not_ready: "source not settled",
};

/** The stream's state: a badge, the work it owes, and its languages. */
function StreamStateRow({ stream }: { stream: ConvergenceStream }) {
  const facts: string[] = [];
  if (stream.work.needs_work > 0) facts.push(`${stream.work.needs_work} owed`);
  if (stream.work.held > 0) {
    const reason = stream.hold_reason ? holdReasonLabel[stream.hold_reason] : undefined;
    facts.push(reason ? `${stream.work.held} held: ${reason}` : `${stream.work.held} held`);
  }
  if (stream.work.needs_person > 0) facts.push(`${stream.work.needs_person} need a person`);
  const languages = stream.languages ?? [];
  return (
    <div
      className="flex flex-wrap items-center gap-2 text-[11px]"
      data-testid="stream-state"
      data-state={stream.state}
    >
      <Badge
        variant="secondary"
        className={cn("text-[10px]", streamStateColor[stream.state] ?? "bg-muted")}
      >
        {streamStateLabel[stream.state] ?? stream.state}
      </Badge>
      {facts.length > 0 && <span className="text-muted-foreground">{facts.join(" · ")}</span>}
      {languages.map((l) => (
        <Badge
          key={l.locale}
          variant="outline"
          className={cn(
            "font-mono text-[10px]",
            l.state === "passed" ? "text-success" : "text-warning-ink",
          )}
          title={l.state === "passed" ? "Owes no work" : "Owes work"}
        >
          {l.locale}
        </Badge>
      ))}
    </div>
  );
}

function ts(value?: string): string {
  if (!value) return "·";
  return new Date(value).toLocaleString();
}

export interface ConvergenceRunsListProps {
  runs: ConvergenceRun[];
  /** The stream's state, shown above its runs; absent from a server that predates it. */
  stream?: ConvergenceStream | null;
  loading?: boolean;
  selectedRunId?: string | null;
  starting?: boolean;
  cancelingRunId?: string | null;
  onSelect: (runId: string) => void;
  onRunNow: () => void;
  onCancel: (runId: string) => void;
}

/**
 * ConvergenceRunsList shows a project's recent server-side convergence runs
 * (newest first) with state, trigger, pass count, per-locale summary, and
 * start/finish times. A "Run now" button starts a run; each in-flight run gets
 * a Cancel. Presentational — data + mutations are wired by the caller.
 */
export function ConvergenceRunsList({
  runs,
  stream,
  loading,
  selectedRunId,
  starting,
  cancelingRunId,
  onSelect,
  onRunNow,
  onCancel,
}: ConvergenceRunsListProps) {
  return (
    <div className="space-y-3" data-testid="runs-list">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-sm font-semibold">Runs</h2>
          <p className="text-[11px] text-muted-foreground">
            Runs on the server: the team's <code>kapi up</code> for this project.
          </p>
        </div>
        <Button size="sm" onClick={onRunNow} disabled={starting} data-testid="run-now-btn">
          {starting ? "Starting…" : "Run now"}
        </Button>
      </div>

      {stream && <StreamStateRow stream={stream} />}

      {loading ? (
        <div className="space-y-2">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-10 w-full" />
          ))}
        </div>
      ) : runs.length === 0 ? (
        <div className="text-sm text-muted-foreground border border-dashed border-border rounded-md p-6 text-center">
          No runs yet. Start one with “Run now”, or run <code>kapi up</code> locally.
        </div>
      ) : (
        <div className="border border-border rounded-md overflow-hidden">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>State</TableHead>
                <TableHead>Trigger</TableHead>
                <TableHead className="text-right">Passes</TableHead>
                <TableHead>Locales</TableHead>
                <TableHead>Started</TableHead>
                <TableHead>Finished</TableHead>
                <TableHead className="text-right" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {runs.map((run) => (
                <TableRow
                  key={run.id}
                  onClick={() => onSelect(run.id)}
                  data-testid="run-row"
                  className={cn("cursor-pointer", selectedRunId === run.id && "bg-accent/40")}
                >
                  <TableCell>
                    <Badge className={cn("text-[10px]", runStateColor[run.state])}>
                      {stateLabel(run)}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-xs">{triggerLabel(run.trigger)}</TableCell>
                  <TableCell className="text-xs text-right tabular-nums">{run.passes}</TableCell>
                  <TableCell className="text-xs text-muted-foreground">
                    {localeSummary(run)}
                    {run.failing_checks ? (
                      <span className="text-destructive" title={FAILING_SCOPE}>
                        {" · "}
                        {run.failing_checks} failing checks
                      </span>
                    ) : null}
                  </TableCell>
                  <TableCell className="text-[11px] text-muted-foreground">
                    {ts(run.created_at)}
                  </TableCell>
                  <TableCell className="text-[11px] text-muted-foreground">
                    {ts(run.finished_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    {run.state === "running" && (
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-7 text-destructive hover:text-destructive"
                        disabled={cancelingRunId === run.id}
                        onClick={(e) => {
                          e.stopPropagation();
                          onCancel(run.id);
                        }}
                      >
                        {cancelingRunId === run.id ? "Canceling…" : "Cancel"}
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </div>
  );
}
