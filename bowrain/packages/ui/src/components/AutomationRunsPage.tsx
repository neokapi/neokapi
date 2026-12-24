import { Badge, Button, Card, cn, When } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useState, useEffect, useCallback, useMemo } from "react";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { useAutomationRunEvents } from "../hooks/useAutomationRunEvents";
import { ArrowLeft } from "./icons";
import { ruleLabel } from "./ruleLabel";
import type {
  AutomationRun,
  AutomationStep,
  AutomationLogEntry,
  RunStatus,
  StepStatus,
} from "../types/api";

// ---------------------------------------------------------------------------
// Status helpers
// ---------------------------------------------------------------------------

const runStatusColor: Record<RunStatus, string> = {
  pending: "bg-muted text-muted-foreground",
  running: "bg-info/10 text-info dark:bg-info/20 dark:text-info",
  completed: "bg-success/10 text-success dark:bg-success/20 dark:text-success",
  failed: "bg-destructive/10 text-destructive dark:bg-destructive/20 dark:text-destructive",
  partial: "bg-warning/10 text-warning-ink dark:bg-warning/20",
  cancelled: "bg-muted text-muted-foreground",
};

const stepStatusIcon: Record<StepStatus, string> = {
  pending: "\u25CB", // ○
  running: "\u25CF", // ●
  completed: "\u2713", // ✓
  failed: "\u2717", // ✗
  skipped: "\u00B7", // ·
};

const stepStatusColor: Record<StepStatus, string> = {
  pending: "text-muted-foreground",
  running: "text-info animate-pulse",
  completed: "text-success",
  failed: "text-destructive",
  skipped: "text-muted-foreground",
};

function duration(startedAt: string, endedAt?: string): string {
  const start = new Date(startedAt).getTime();
  const end = endedAt ? new Date(endedAt).getTime() : Date.now();
  const ms = end - start;
  if (ms < 1000) return `${ms}ms`;
  const secs = Math.floor(ms / 1000);
  if (secs < 60) return `${secs}s`;
  return `${Math.floor(secs / 60)}m ${secs % 60}s`;
}

function runStatusLabel(status: RunStatus): string {
  const labels: Record<RunStatus, string> = {
    pending: t("pending", "status of an automation run"),
    running: t("running", "status of an automation run"),
    completed: t("completed", "status of an automation run"),
    failed: t("failed", "status of an automation run"),
    partial: t("partial", "status of an automation run"),
    cancelled: t("cancelled", "status of an automation run"),
  };
  return labels[status] ?? status;
}

/** The files a run covers. The event that started it names them, joined by commas. */
function runFiles(run: AutomationRun): string[] {
  const names = (run.trigger_data?.items ?? "").split(",").map((name) => name.trim());
  return [...new Set(names.filter(Boolean))];
}

/** What one card of the run list says about its size: its steps, and how many files it covers. */
function runSize(run: AutomationRun): string {
  const steps = t("{done}/{count, plural, one {# step} other {# steps}}", {
    done: run.done_count,
    count: run.step_count,
  });
  const files = runFiles(run).length;
  if (files === 0) return steps;
  return `${steps} \u00B7 ${t("{count, plural, one {# file} other {# files}}", { count: files })}`;
}

function triggerLabel(triggerType: string): string {
  const labels: Record<string, string> = {
    "connector.push.completed": t("Content pushed"),
    "push.automations.completed": t("Automations completed"),
    "source.review.completed": t("Source review completed"),
    "project.updated": t("Project updated"),
  };
  return labels[triggerType] || triggerType;
}

function actionLabel(actionType: string): string {
  const labels: Record<string, string> = {
    auto_translate: t("AI Translation"),
    auto_extract: t("Entity Extraction"),
    create_review_tasks: t("Create Review Tasks"),
    create_source_review: t("Source Review"),
    notify: t("Notification"),
  };
  return labels[actionType] || actionType;
}

// ---------------------------------------------------------------------------
// Props
// ---------------------------------------------------------------------------

export interface AutomationRunsPageProps {
  projectId: string;
  /**
   * Follow the selected run over its server-sent event stream, so each step
   * shows as it starts and finishes. The stream is a same-origin EventSource
   * authenticated by the session cookie, which only the web app holds; the
   * desktop app leaves this off and polls the run instead.
   */
  live?: boolean;
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

export function AutomationRunsPage({ projectId, live = false }: AutomationRunsPageProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";

  const [runs, setRuns] = useState<AutomationRun[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [polledSteps, setPolledSteps] = useState<AutomationStep[]>([]);
  const [selectedStepId, setSelectedStepId] = useState<string | null>(null);
  const [logs, setLogs] = useState<AutomationLogEntry[]>([]);
  const [loading, setLoading] = useState(true);

  // Fetch runs.
  const loadRuns = useCallback(async () => {
    if (!ws || !projectId) return;
    try {
      const result = await api.listAutomationRuns(ws, projectId, undefined, 20);
      setRuns(result);
    } catch {
      // ignore
    } finally {
      setLoading(false);
    }
  }, [api, ws, projectId]);

  useEffect(() => {
    void loadRuns();
    // Poll every 5s for new runs.
    const interval = setInterval(loadRuns, 5000);
    return () => clearInterval(interval);
  }, [loadRuns]);

  // The selected run's stream. While it is open its frames carry the run
  // and the steps, and the step poll below stays idle; once it has closed on
  // the settled run there is nothing left to poll. A stream that cannot
  // open, or drops, leaves the poll running.
  const stream = useAutomationRunEvents(ws, projectId, selectedRunId, live);
  const pollSteps = !stream.connected && !stream.done;

  // Fetch run detail when selected.
  useEffect(() => {
    if (!selectedRunId || !ws || !pollSteps) return;
    let cancelled = false;
    const load = async () => {
      try {
        const { steps: s } = await api.getAutomationRun(ws, projectId, selectedRunId);
        if (!cancelled) setPolledSteps(s);
      } catch {
        /* ignore */
      }
    };
    void load();
    const interval = setInterval(load, 3000);
    return () => {
      cancelled = true;
      clearInterval(interval);
    };
  }, [api, ws, projectId, selectedRunId, pollSteps]);

  // The list settles once the stream closes on the run's final state.
  const streamDone = stream.done;
  useEffect(() => {
    if (streamDone) void loadRuns();
  }, [streamDone, loadRuns]);

  const steps = stream.steps ?? polledSteps;
  const streamedRun = stream.run;
  const shownRuns = useMemo(
    () => (streamedRun ? runs.map((r) => (r.id === streamedRun.id ? streamedRun : r)) : runs),
    [runs, streamedRun],
  );

  // Fetch logs when step selected.
  useEffect(() => {
    if (!selectedStepId || !selectedRunId || !ws) return;
    let cancelled = false;
    const load = async () => {
      try {
        const result = await api.listStepLogs(ws, projectId, selectedRunId, selectedStepId);
        if (!cancelled) setLogs(result);
      } catch {
        /* ignore */
      }
    };
    void load();
    const interval = setInterval(load, 3000);
    return () => {
      cancelled = true;
      clearInterval(interval);
    };
  }, [api, ws, projectId, selectedRunId, selectedStepId]);

  if (loading) {
    return <div className="text-sm text-muted-foreground p-4">Loading automation runs...</div>;
  }

  if (runs.length === 0) {
    return (
      <div className="text-sm text-muted-foreground p-4">
        No automation runs yet. Push content to trigger automations.
      </div>
    );
  }

  const selectedRun = shownRuns.find((r) => r.id === selectedRunId);
  const files = selectedRun ? runFiles(selectedRun) : [];

  return (
    <div className="flex h-full min-h-0 gap-4">
      {/* Run list. On a narrow screen the selected run takes its place. */}
      <div
        className={cn(
          "w-full shrink-0 space-y-2 overflow-y-auto md:block md:w-[320px]",
          selectedRun && "hidden",
        )}
      >
        <h3 className="text-sm font-semibold mb-2">Automation Runs</h3>
        {shownRuns.map((run) => (
          <Card
            key={run.id}
            className={cn(
              "overflow-hidden p-0 transition-colors hover:bg-accent/50",
              selectedRunId === run.id && "ring-1 ring-primary bg-accent/30",
            )}
          >
            <button
              type="button"
              aria-pressed={selectedRunId === run.id}
              className="block w-full cursor-pointer p-3 text-left"
              onClick={() => {
                setSelectedRunId(run.id);
                setPolledSteps([]);
                setSelectedStepId(null);
                setLogs([]);
              }}
            >
              <span className="mb-1 flex items-center justify-between">
                <Badge className={cn("text-[10px]", runStatusColor[run.status])}>
                  {runStatusLabel(run.status)}
                </Badge>
                <span className="text-[10px] text-muted-foreground">
                  <When iso={run.started_at} relative />
                </span>
              </span>
              <span className="block truncate text-xs font-medium">
                {triggerLabel(run.trigger_type)}
              </span>
              <span className="mt-0.5 block text-[10px] text-muted-foreground">{runSize(run)}</span>
              {run.status !== "pending" && (
                <span className="block text-[10px] text-muted-foreground">
                  {duration(run.started_at, run.ended_at)}
                </span>
              )}
            </button>
          </Card>
        ))}
      </div>

      {/* Run detail + steps */}
      <div className={cn("min-w-0 flex-1 overflow-y-auto md:block", !selectedRun && "hidden")}>
        {selectedRun ? (
          <div className="space-y-3">
            <Button
              variant="ghost"
              size="sm"
              className="md:hidden"
              onClick={() => setSelectedRunId(null)}
            >
              <ArrowLeft aria-hidden />
              <>All runs</>
            </Button>
            <div className="flex items-center justify-between">
              <div>
                <h3 className="text-sm font-semibold">{triggerLabel(selectedRun.trigger_type)}</h3>
                <p className="text-[11px] text-muted-foreground">
                  Run {selectedRun.id.slice(0, 8)} &middot;{" "}
                  {duration(selectedRun.started_at, selectedRun.ended_at)}
                </p>
              </div>
              {selectedRun.status === "running" && (
                <Button
                  size="sm"
                  variant="destructive"
                  onClick={async () => {
                    await api.cancelAutomationRun(ws, projectId, selectedRun.id);
                    void loadRuns();
                  }}
                >
                  Cancel
                </Button>
              )}
            </div>

            {/* Steps */}
            <div className="space-y-2">
              {steps.map((step) => (
                <Card
                  key={step.id}
                  role="button"
                  tabIndex={0}
                  aria-pressed={selectedStepId === step.id}
                  className={cn(
                    "p-3 cursor-pointer transition-colors hover:bg-accent/50",
                    selectedStepId === step.id && "ring-1 ring-primary",
                  )}
                  onClick={() => setSelectedStepId(step.id)}
                  onKeyDown={(e) => {
                    if (e.key !== "Enter" && e.key !== " ") return;
                    e.preventDefault();
                    setSelectedStepId(step.id);
                  }}
                >
                  <div className="flex items-center gap-2">
                    <span className={cn("text-base", stepStatusColor[step.status])}>
                      {stepStatusIcon[step.status]}
                    </span>
                    <div className="flex-1 min-w-0">
                      <p className="text-xs font-medium">{actionLabel(step.action_type)}</p>
                      <p className="text-[10px] text-muted-foreground">
                        {ruleLabel(step.rule_id, undefined, step.rule_name)}
                      </p>
                    </div>
                    <div className="text-right">
                      {step.total_jobs > 0 && (
                        <p className="text-[10px] text-muted-foreground">
                          {step.done_jobs}/{step.total_jobs} jobs
                        </p>
                      )}
                      {step.task_ids && step.task_ids.length > 0 && (
                        <p className="text-[10px] text-muted-foreground">
                          {step.task_ids.length} tasks
                        </p>
                      )}
                      <p className="text-[10px] text-muted-foreground">
                        {duration(step.started_at, step.ended_at)}
                      </p>
                    </div>
                  </div>
                  {step.total_jobs > 0 && step.status === "running" && (
                    <div className="mt-2 h-1.5 bg-muted rounded-full overflow-hidden">
                      <div
                        className="h-full bg-info rounded-full transition-all"
                        style={{
                          width: `${Math.round((step.done_jobs / step.total_jobs) * 100)}%`,
                        }}
                      />
                    </div>
                  )}
                  {step.error && <p className="text-[10px] text-destructive mt-1">{step.error}</p>}
                </Card>
              ))}
            </div>

            {/* Logs */}
            {selectedStepId && logs.length > 0 && (
              <div className="mt-4">
                <h4 className="text-xs font-semibold mb-2">Logs</h4>
                <div className="bg-muted/50 rounded-md p-2 max-h-[300px] overflow-y-auto font-mono text-[11px] space-y-0.5">
                  {logs.map((log) => (
                    <div key={log.id} className="flex gap-2">
                      <span className="text-muted-foreground shrink-0 w-[60px]">
                        {new Date(log.timestamp).toLocaleTimeString()}
                      </span>
                      <span
                        className={cn(
                          "shrink-0 w-[40px]",
                          log.level === "error" && "text-destructive",
                          log.level === "warn" && "text-warning-ink",
                          log.level === "info" && "text-muted-foreground",
                        )}
                      >
                        {log.level}
                      </span>
                      <span className="break-all">{log.message}</span>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Files */}
            {files.length > 0 && (
              <section aria-labelledby="automation-run-files">
                <h4 id="automation-run-files" className="mb-2 text-xs font-semibold">
                  {t("Files")}{" "}
                  <span className="font-normal text-muted-foreground tabular-nums">
                    {files.length}
                  </span>
                </h4>
                <ul className="space-y-1 text-xs text-muted-foreground" translate="no">
                  {files.map((name) => (
                    <li key={name} className="break-all">
                      {name}
                    </li>
                  ))}
                </ul>
              </section>
            )}
          </div>
        ) : (
          <div className="text-sm text-muted-foreground p-4">Select a run to view details.</div>
        )}
      </div>
    </div>
  );
}
