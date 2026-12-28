import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, EmptyState, LoadingFrame, Skeleton, TextShape } from "@neokapi/ui-primitives";
import { ContextAtlas } from "@neokapi/context-atlas";
import type { AtlasData } from "@neokapi/context-atlas";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";

export interface ContextAtlasViewProps {
  tabID: string;
  /** Injected in tests and stories; production reads the Wails backend. */
  data?: AtlasData;
  /** Open a file the evidence names, in Explore. */
  onOpenEvidence?: (path: string) => void;
  /** Return to Explore. Absent, the atlas is Explore itself and draws no way back. */
  onBack?: () => void;
}

/**
 * The atlas, one step inside Explore: the project's rules, notes, terms and
 * content on the axes they sit on, over time. The atlas is read once per visit, the same
 * read `kapi context atlas --json` prints; every view after that is drawn from
 * it without another call, so moving the window or the columns is immediate.
 */
export function ContextAtlasView({ tabID, data, onOpenEvidence, onBack }: ContextAtlasViewProps) {
  const atlas = useQuery({
    queryKey: qk.projectContextAtlas(tabID),
    queryFn: () => api.projectContextAtlas(tabID),
    enabled: data === undefined,
  });
  const resolved = data ?? atlas.data ?? undefined;
  if (!resolved) {
    if (atlas.isError) {
      return (
        <EmptyState
          title="The atlas could not be read"
          description={String(atlas.error)}
          className="m-6"
        />
      );
    }
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      {onBack && (
        <div className="shrink-0 px-6 pt-4">
          <Button size="sm" variant="ghost" data-slot="atlas-back" onClick={onBack}>
            <ArrowLeft size={14} />
            {t("Explore")}
          </Button>
        </div>
      )}
      {resolved ? (
        <ContextAtlas
          data={resolved}
          onOpenEvidence={onOpenEvidence}
          className="min-h-0 flex-1 overflow-auto px-6 py-5"
        />
      ) : (
        <LoadingFrame className="flex min-h-0 flex-1 flex-col gap-4 px-6 py-5">
          <div className="flex h-8 items-center">
            <TextShape className="w-48" />
          </div>
          <Skeleton className="h-72 w-full" />
        </LoadingFrame>
      )}
    </div>
  );
}
