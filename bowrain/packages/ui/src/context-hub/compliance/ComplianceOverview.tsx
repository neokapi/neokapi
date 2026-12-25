// One project's compliance (AD-021): what its translations score against the
// voice where each sits. It reuses the score gauge, the dimension breakdown and
// the drift banner.
import { useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  SectionHeading,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
} from "@neokapi/ui-primitives";
import { useProjects } from "../../hooks/useProjectApi";
import {
  useVoiceSummary,
  useVoiceTrends,
  useVoiceDrift,
  useVoiceProfiles,
} from "../../hooks/useVoiceApi";
import { barForProfile } from "../../voice/complianceBar";
import { VoiceScoreGauge } from "../../voice/VoiceScoreGauge";
import { VoiceDimensionBreakdown } from "../../voice/VoiceDimensionBreakdown";
import { DriftAlert } from "../../voice/DriftAlert";
import type { VoiceLanguageSummary } from "../../voice/types";
import { EmptyState } from "../shell/atoms";
import { ScoreTrendChart, trendPoints } from "./ScoreTrendChart";

export interface ComplianceOverviewProps {
  /** The project whose scores it shows. Without one the reader chooses it here. */
  projectId?: string;
}

export function ComplianceOverview({ projectId: picked }: ComplianceOverviewProps) {
  const { data: projects, isLoading: projectsLoading } = useProjects();
  const [chosen, setChosen] = useState("");
  const project =
    projects?.find((p) => p.id === (picked ?? chosen)) ?? (picked ? undefined : projects?.[0]);
  const projectId = project?.id ?? "";
  // The stream the projects table above counts too.
  const stream = project?.default_stream;
  const {
    data: summary,
    isLoading: summaryLoading,
    isError: summaryFailed,
  } = useVoiceSummary(projectId, stream);
  const { data: trends, isError: trendsFailed } = useVoiceTrends(projectId, stream);
  const { data: drift } = useVoiceDrift(projectId, { stream });
  const { data: profiles } = useVoiceProfiles();

  const texts = summary?.texts ?? 0;
  const waiting = summary?.waiting ?? 0;
  const dimensions = summary?.dimensions ?? [];
  const points = trendPoints(trends ?? []);
  const hasData = texts > 0 || waiting > 0 || points.length > 0 || trendsFailed;
  // One bar for the whole project: that of the voice most translations are
  // held to.
  const main = summary?.languages.reduce<VoiceLanguageSummary | undefined>(
    (most, l) => (!most || l.texts > most.texts ? l : most),
    undefined,
  );
  const bar = barForProfile(profiles, main?.profile_id);

  // With no project there is nothing to score, and the projects list above
  // already says so.
  if (!projectsLoading && (!projects || projects.length === 0)) return null;

  return (
    <section
      data-slot="compliance-trend"
      aria-labelledby="compliance-trend-heading"
      className="space-y-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div id="compliance-trend-heading">
          <SectionHeading>{t("Score")}</SectionHeading>
        </div>
        {!picked && projects && projects.length > 0 && (
          <Select value={projectId} onValueChange={setChosen}>
            <SelectTrigger size="sm" className="w-48 text-xs" aria-label={t("Project")}>
              <SelectValue placeholder="Choose a project" />
            </SelectTrigger>
            <SelectContent>
              {projects.map((p) => (
                <SelectItem key={p.id} value={p.id} className="text-xs">
                  {p.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>

      {projectsLoading ? (
        <Skeleton className="h-44 w-full" />
      ) : summaryLoading ? (
        <Skeleton className="h-44 w-full" />
      ) : summaryFailed ? (
        <EmptyState
          title="The scores could not be read"
          description="Open this page again in a moment."
          className="py-10"
        />
      ) : !hasData ? (
        <EmptyState
          title="No voice scores yet"
          description="A translation gets a score once a voice profile applies to it. Bind one to this project or to a collection."
          className="py-10"
        />
      ) : (
        <div className="grid gap-6 lg:grid-cols-12">
          <div className="flex flex-col items-center justify-center gap-3 lg:col-span-3">
            {summary?.overall == null ? (
              <p className="text-sm text-muted-foreground">No score yet</p>
            ) : (
              <div className="relative">
                <VoiceScoreGauge score={summary.overall} bar={bar} size={132} />
              </div>
            )}
            <div className="space-y-1 text-center text-xs text-muted-foreground">
              <p>
                {t("{count, plural, one {# translation scored} other {# translations scored}}", {
                  count: texts,
                })}
              </p>
              {waiting > 0 && (
                <p data-slot="compliance-waiting">
                  {t(
                    "{count, plural, one {# still waits for a score} other {# still wait for a score}}",
                    { count: waiting },
                  )}
                </p>
              )}
            </div>
          </div>

          <div className="lg:col-span-4">
            {dimensions.length > 0 ? (
              <VoiceDimensionBreakdown dimensions={dimensions} bar={bar} />
            ) : (
              <p className="text-xs text-muted-foreground">No dimension data yet.</p>
            )}
          </div>

          <div className="space-y-3 lg:col-span-5">
            {points.length > 0 ? (
              <>
                <ScoreTrendChart points={points} />
                {drift && <DriftAlert drift={drift} showStable />}
              </>
            ) : trendsFailed ? (
              <p className="text-xs text-muted-foreground" role="status">
                The trend could not be read. Open this page again in a moment.
              </p>
            ) : (
              <p className="text-xs text-muted-foreground">
                No trend yet. It starts on the first day this project has a score for every
                translation.
              </p>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
