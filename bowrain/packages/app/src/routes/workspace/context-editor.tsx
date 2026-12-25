import { useState, useEffect, useCallback } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import {
  VoiceProfileWizard,
  StarterPackPicker,
  ErrorNotice,
  useVoiceProfile,
  useCreateVoiceProfile,
  useUpdateVoiceProfile,
  useCreateFromStarter,
  useAnalytics,
  AnalyticsEvents,
  PageContainer,
  voiceChanges,
  useWorkspacePermissions,
  VoiceIsSuggested,
  whoDecidesVoices,
  Button,
} from "@neokapi/ui";
import type { CreateVoiceProfileRequest, StarterPackMeta, VoiceProfile } from "@neokapi/ui";
import type { WorkspaceRouteContext } from "..";

export function ContextEditorRoute() {
  const navigate = useNavigate();
  const { workspace, profileId } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({
    strict: false,
  }) as WorkspaceRouteContext;

  const isNew = profileId === "new";
  const [showPicker, setShowPicker] = useState(false);
  const [starterError, setStarterError] = useState<unknown>(null);
  const [saveError, setSaveError] = useState<unknown>(null);
  // What was saved stands as a suggestion.
  const [waits, setWaits] = useState(false);
  const { data: may } = useWorkspacePermissions();

  // Show picker on first render for new profiles (triggered via "From Starter" button)
  const [pickerShownOnce, setPickerShownOnce] = useState(false);

  const { data: profile } = useVoiceProfile(isNew ? "" : (profileId ?? ""));
  const createMutation = useCreateVoiceProfile();
  const updateMutation = useUpdateVoiceProfile();
  const createFromStarter = useCreateFromStarter();
  const { capture } = useAnalytics();

  useEffect(() => {
    const name = isNew ? "New Profile" : (profile?.name ?? "Edit Profile");
    document.title = `${name} · Voice · ${activeWorkspace?.name ?? ""} · Bowrain`;
  }, [isNew, profile?.name, activeWorkspace?.name]);

  // Auto-show picker for new profiles on initial load
  useEffect(() => {
    if (isNew && !pickerShownOnce) {
      setShowPicker(true);
      setPickerShownOnce(true);
    }
  }, [isNew, pickerShownOnce]);

  const handleCancel = useCallback(() => {
    void navigate({
      to: "/$workspace/context/voice",
      params: { workspace: workspace ?? "" },
    });
  }, [navigate, workspace]);

  const handleSave = useCallback(
    async (data: CreateVoiceProfileRequest, opened?: VoiceProfile) => {
      setSaveError(null);
      let suggested = false;
      try {
        if (opened) {
          const changes = voiceChanges(opened, { ...opened, ...data });
          if (changes.length > 0) {
            suggested = !(await updateMutation.mutateAsync({ profileId: opened.id, changes }));
          }
        } else {
          suggested = !(await createMutation.mutateAsync(data));
        }
      } catch (err) {
        setSaveError(err);
        return;
      }
      if (suggested) {
        setWaits(true);
        return;
      }
      capture(AnalyticsEvents.brandVoiceSaved, { mode: isNew ? "created" : "updated" });
      void navigate({
        to: "/$workspace/context/voice",
        params: { workspace: workspace ?? "" },
      });
    },
    [isNew, createMutation, updateMutation, capture, navigate, workspace],
  );

  // Selecting a starter pack creates the profile from the server's authoritative
  // template (core/profile/packs/*.yaml) and opens it in the editor for review —
  // no client-side copy of the pack content to drift from the source.
  const handleSelectPack = useCallback(
    async (pack: StarterPackMeta) => {
      setStarterError(null);
      try {
        const created = await createFromStarter.mutateAsync({
          pack: pack.name,
          name: pack.label,
        });
        setShowPicker(false);
        if (!created) {
          setWaits(true);
          return;
        }
        capture(AnalyticsEvents.brandVoiceSaved, { mode: "created", source: "starter" });
        void navigate({
          to: "/$workspace/context/voice/$profileId",
          params: { workspace: workspace ?? "", profileId: created.id },
        });
      } catch (err) {
        setStarterError(err);
      }
    },
    [createFromStarter, capture, navigate, workspace],
  );

  const handleScratch = useCallback(() => {
    setShowPicker(false);
  }, []);

  if (!isNew && !profile) {
    return (
      <div className="flex items-center justify-center h-64 text-sm text-muted-foreground">
        Loading profile...
      </div>
    );
  }

  const wizardProfile = isNew ? undefined : (profile ?? undefined);

  if (waits) {
    return (
      <PageContainer width="wide">
        <div role="status" className="max-w-prose space-y-4 text-sm text-muted-foreground">
          <p>
            {t("Suggested.", "a change that waits for somebody's decision")} {whoDecidesVoices()}
          </p>
          <Button variant="outline" size="sm" onClick={handleCancel}>
            {t("Voice profiles")}
          </Button>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      {may?.suggests_voices && (
        <div className="mb-4 max-w-prose">
          <VoiceIsSuggested />
        </div>
      )}
      <StarterPackPicker
        open={showPicker}
        onOpenChange={setShowPicker}
        onSelect={handleSelectPack}
        onScratch={handleScratch}
        busy={createFromStarter.isPending}
      />
      {starterError != null && (
        <div className="mb-4 max-w-prose">
          <ErrorNotice error={starterError} title="Could not create the profile from that pack" />
        </div>
      )}
      {saveError != null && (
        <div className="mb-4 max-w-prose">
          <ErrorNotice error={saveError} title={t("The voice was not saved")} />
        </div>
      )}
      <VoiceProfileWizard
        key={profileId}
        profile={wizardProfile}
        onSave={handleSave}
        onCancel={handleCancel}
      />
    </PageContainer>
  );
}
