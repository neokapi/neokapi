import { useEffect, useCallback } from "react";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { t } from "@neokapi/i18n-react/runtime";
import {
  ErrorNotice,
  VoiceProfileList,
  VoiceProfilesSkeleton,
  useVoiceProfiles,
  useDeleteVoiceProfile,
  useWorkspacePermissions,
  PageContainer,
} from "@neokapi/ui";
import type { VoiceProfile } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";

export function ContextVoiceProfilesRoute() {
  const navigate = useNavigate();
  const { workspace } = useParams({ strict: false });
  const { activeWorkspace, contextScanAvailable } = useRouteContext({
    strict: false,
  }) as WorkspaceRouteContext;

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Voice · Context · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  const { data: profiles, isLoading, error, refetch } = useVoiceProfiles();
  const deleteMutation = useDeleteVoiceProfile();
  const { data: may } = useWorkspacePermissions();

  const handleSelect = useCallback(
    (profile: VoiceProfile) => {
      void navigate({
        to: "/$workspace/context/voice/$profileId",
        params: { workspace: workspace ?? "", profileId: profile.id },
      });
    },
    [navigate, workspace],
  );

  const handleCreate = useCallback(() => {
    void navigate({
      to: "/$workspace/context/voice/$profileId",
      params: { workspace: workspace ?? "", profileId: "new" },
    });
  }, [navigate, workspace]);

  const handleScanVoice = useCallback(() => {
    void navigate({
      to: "/$workspace/context/scan",
      params: { workspace: workspace ?? "" },
    });
  }, [navigate, workspace]);

  const handleLocalLane = useCallback(() => {
    void navigate({
      to: "/$workspace/settings/connections/assistant",
      params: { workspace: workspace ?? "" },
    });
  }, [navigate, workspace]);

  const handleReview = useCallback(() => {
    void navigate({
      to: "/$workspace/review",
      params: { workspace: workspace ?? "" },
      search: { kind: "suggestion" },
    });
  }, [navigate, workspace]);

  const handleDelete = useCallback(
    async (profileId: string) => {
      // The delete names the version of the profile the list showed.
      const revision = profiles?.find((p) => p.id === profileId)?.revision;
      return deleteMutation.mutateAsync({ id: profileId, revision });
    },
    [deleteMutation, profiles],
  );

  if (isLoading) {
    return <VoiceProfilesSkeleton />;
  }

  if (error && !profiles) {
    return (
      <PageContainer width="wide">
        <ErrorNotice
          error={error}
          title={t("The voice profiles could not be read")}
          onRetry={() => void refetch()}
        />
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      <VoiceProfileList
        profiles={profiles ?? []}
        onSelect={handleSelect}
        onCreate={handleCreate}
        onDelete={handleDelete}
        suggests={may?.suggests_voices}
        onReview={handleReview}
        // Only servers running the brand-scan job system get the hosted-scan
        // CTA; the local lane (kapi Agent Skill) is always available.
        onScanVoice={contextScanAvailable ? handleScanVoice : undefined}
        onLocalLane={handleLocalLane}
        onOpenApplies={() =>
          void navigate({
            to: "/$workspace/context/voice/applies",
            params: { workspace: workspace ?? "" },
          })
        }
        onOpenCompliance={() =>
          void navigate({
            to: "/$workspace/context/voice/compliance",
            params: { workspace: workspace ?? "" },
          })
        }
      />
    </PageContainer>
  );
}
