import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Sparkles, SkipForward } from "lucide-react";
import { Badge, ActionCard, PageContainer, RowsShape } from "@neokapi/ui-primitives";
import type { KapiProject } from "../types/api";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";

export interface ProjectPresetPageProps {
  tabID: string;
  detectedPreset: string;
  onApplied: (project: KapiProject) => void;
  onSkip: () => void;
}

export function ProjectPresetPage({
  tabID,
  detectedPreset,
  onApplied,
  onSkip,
}: ProjectPresetPageProps) {
  const [applying, setApplying] = useState(false);
  const presetsQuery = useQuery({
    queryKey: qk.presets(),
    queryFn: () => api.listPresets(),
  });
  const presets = presetsQuery.data ?? [];

  const detected = presets.find((p) => p.name === detectedPreset);
  const others = presets.filter((p) => p.name !== detectedPreset);

  const handleApply = async (presetName: string) => {
    setApplying(true);
    try {
      const updated = await api.applyPreset(tabID, presetName);
      if (updated) onApplied(updated);
    } catch {
      setApplying(false);
    }
  };

  return (
    <div className="flex h-full items-center">
      <PageContainer width="narrow">
        <h1 className="mb-2 text-center text-xl font-semibold">Configure the project</h1>
        <p className="mb-8 text-center text-sm text-muted-foreground">
          We detected an existing codebase. Apply a preset to configure content patterns and
          workflows automatically.
        </p>

        <div className="space-y-3">
          {presetsQuery.isLoading && <RowsShape look="cards" rows={3} mark="icon" second />}
          {detected && (
            <>
              <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                Recommended
              </p>
              <ActionCard
                icon={<Sparkles size={20} />}
                title={detected.name}
                description={detected.description}
                badge={
                  <Badge variant="secondary" className="text-[10px]">
                    detected
                  </Badge>
                }
                highlighted
                loading={applying}
                disabled={applying}
                onClick={() => handleApply(detected.name)}
              />
            </>
          )}

          {others.length > 0 && (
            <>
              <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                Other presets
              </p>
              {others.map((p) => (
                <ActionCard
                  key={p.name}
                  icon={<Sparkles size={20} />}
                  title={p.name}
                  description={p.description}
                  disabled={applying}
                  onClick={() => handleApply(p.name)}
                />
              ))}
            </>
          )}

          <ActionCard
            icon={<SkipForward size={20} />}
            title="Skip"
            description="Configure everything manually in Settings."
            disabled={applying}
            onClick={onSkip}
          />
        </div>
      </PageContainer>
    </div>
  );
}
