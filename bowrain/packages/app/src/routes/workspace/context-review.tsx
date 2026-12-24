import { useEffect, useState, useCallback } from "react";
import { useNavigate, useParams, useRouteContext, useSearch } from "@tanstack/react-router";
import {
  CandidateReview,
  BlastRadiusSummary,
  Badge,
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  SimpleTooltip,
  useVoiceCandidates,
  usePromoteVoiceRule,
  useRejectVoiceRule,
  useEvaluateVoiceRule,
  useVoiceDrift,
  useVoiceProfiles,
  useUserDisplayNames,
  PageHeader,
  PageContainer,
} from "@neokapi/ui";
import type { CandidateRule, BlastRadius, DriftResult } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";
import { useProjectScope } from "../project-scope";

/**
 * The correction-learning loop's review surface: the rules a team's repeated
 * corrections suggest for a voice profile, as a list and a detail pane. Keeping
 * one writes it into the workspace's terms as a versioned check, rejecting one
 * stops it surfacing again. `?profile=` names the voice profile; without it the
 * page opens on the first. With a project picked, a rule can be measured over
 * that project's content, and the header says when its compliance is drifting.
 */
export function ContextReviewRoute() {
  const navigate = useNavigate();
  const { activeWorkspace, user } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { workspace } = useParams({ strict: false });
  const { profile: named } = useSearch({ strict: false }) as { profile?: string };
  const { projectId = "" } = useProjectScope();
  const { data: profiles, isLoading: profilesLoading } = useVoiceProfiles();
  const profile = profiles?.find((p) => p.id === named) ?? profiles?.[0];
  const pid = profile?.id ?? "";

  // Decided rules are part of the list, in closed groups, so who decided what
  // stays one click away.
  const { data: candidates, isLoading, error } = useVoiceCandidates(pid, { all: true });
  const promote = usePromoteVoiceRule(pid);
  const reject = useRejectVoiceRule(pid);
  const evaluate = useEvaluateVoiceRule(pid);
  const { data: drift } = useVoiceDrift(projectId);
  const { nameOf } = useUserDisplayNames();

  const [preview, setPreview] = useState<{ term: string; radius: BlastRadius } | null>(null);
  const [failed, setFailed] = useState<{ term: string; error: unknown } | null>(null);

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Voice rules · Review · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const onPromote = useCallback(
    (c: CandidateRule, replacement?: string) => {
      setFailed(null);
      promote.mutate(
        {
          term: c.term,
          replacement: replacement ?? c.replacement,
          correction_count: c.correction_count,
        },
        { onError: (err) => setFailed({ term: c.term, error: err }) },
      );
    },
    [promote],
  );
  const onReject = useCallback(
    (c: CandidateRule) => {
      setFailed(null);
      reject.mutate(
        { term: c.term, replacement: c.replacement },
        { onError: (err) => setFailed({ term: c.term, error: err }) },
      );
    },
    [reject],
  );
  // Preview impact is only meaningful against a chosen project's content.
  const onEvaluate = useCallback(
    (c: CandidateRule) => {
      if (!projectId) return;
      evaluate.mutate(
        { term: c.term, replacement: c.replacement, project_id: projectId },
        { onSuccess: (radius) => setPreview({ term: c.term, radius }) },
      );
    },
    [evaluate, projectId],
  );

  const busyTerm = promote.isPending
    ? promote.variables?.term
    : reject.isPending
      ? reject.variables?.term
      : evaluate.isPending
        ? evaluate.variables?.term
        : undefined;

  return (
    <PageContainer width="full" className="gap-4 px-6 py-5">
      <PageHeader
        className="mb-0"
        title="Voice rules"
        actions={
          <>
            {projectId && drift?.drifted ? <DriftChip drift={drift} /> : null}
            <label className={pid ? "flex items-center gap-2 text-sm" : "hidden"}>
              <span className="text-[11px] text-muted-foreground">Voice profile</span>
              <select
                value={pid}
                data-testid="voice-rules-profile"
                onChange={(e) =>
                  void navigate({
                    to: "/$workspace/review/voice-rules",
                    params: { workspace: workspace ?? "" },
                    search: { profile: e.target.value },
                    replace: true,
                  })
                }
                className="rounded-md border bg-background px-2 py-1 text-sm"
              >
                {profiles?.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </label>
          </>
        }
      />

      <CandidateReview
        className="min-h-0 flex-1"
        // A workspace with no voice profile has no suggested rule either.
        candidates={pid || profilesLoading ? (candidates ?? null) : []}
        loading={isLoading || profilesLoading}
        error={error}
        busyTerm={busyTerm}
        failed={failed}
        onPromote={onPromote}
        onReject={onReject}
        onEvaluate={projectId ? onEvaluate : undefined}
        onOpenConcept={(cid) =>
          void navigate({
            to: "/$workspace/context/terms/$cid",
            params: { workspace: workspace ?? "", cid },
          })
        }
        nameOf={nameOf}
        currentUserId={user?.id}
      />

      <Dialog open={preview !== null} onOpenChange={(open) => !open && setPreview(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>If you keep &ldquo;{preview?.term}&rdquo;</DialogTitle>
          </DialogHeader>
          {preview ? <BlastRadiusSummary radius={preview.radius} /> : null}
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}

/** The chosen project's compliance drift, as a status with its numbers in the tooltip. */
function DriftChip({ drift }: { drift: DriftResult }) {
  return (
    <SimpleTooltip
      content={
        <>
          Recent average {drift.recent_avg.toFixed(1)}, baseline {drift.baseline_avg.toFixed(1)},
          down {drift.drop.toFixed(1)} over {drift.recent_days} days
          {drift.reason ? `. ${drift.reason}` : ""}
        </>
      }
    >
      <Badge
        variant="warning"
        data-slot="review-drift"
        tabIndex={0}
        className="text-[11px] font-normal"
      >
        Compliance drifting
      </Badge>
    </SimpleTooltip>
  );
}
