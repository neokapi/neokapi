// A project's settings: where its content sits, and what runs on it.
//
// The voice governing the project is the shared VoiceBindingSelect over the
// workspace's profiles, the same form kapi desktop binds a recipe's voice
// with. Streams and collections override it in their own dialogs.

import { useCallback, useState } from "react";
import { useNavigate, useRouteContext } from "@tanstack/react-router";
import { useMutation, useSuspenseQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  useApi,
  useStream,
  Card,
  CardContent,
  ConfirmDialog,
  ErrorNotice,
  ProjectFormDialog,
  SectionHeading,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SettingsRow,
  Switch,
  VoiceBindingSelect,
  voiceProfileOptions,
  type ConvergePolicy,
  type ProjectFormData,
} from "@neokapi/ui";
import { Compass, Workflow } from "lucide-react";
import type { WorkspaceRouteContext } from "..";
import { allProjects, useProjectScope } from "../project-scope";
import {
  invalidateProjectQueries,
  projectQueryOptions,
  voiceProfilesQueryOptions,
} from "../../queries";
import { ModelQualityCard } from "./model-quality-card";
import { SettingsLink, SettingsPage } from "./settings-page";

export function ProjectSettingsRoute() {
  const { projectId } = useProjectScope();
  const adapter = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const { activeStream } = useStream();

  const { data: project } = useSuspenseQuery(
    projectQueryOptions(adapter, ws, projectId!, activeStream),
  );

  const { data: voiceProfiles } = useQuery(voiceProfilesQueryOptions(adapter, ws));

  const invalidateProject = useCallback(() => {
    invalidateProjectQueries(queryClient, ws, project.id);
  }, [queryClient, ws, project.id]);

  const setProperty = async (key: string, value: string) => {
    await adapter.updateProject(ws, project.id, { properties: { [key]: value } });
    invalidateProject();
  };

  const [editing, setEditing] = useState(false);
  const edit = useMutation({
    mutationFn: ({ name, target_languages }: ProjectFormData) =>
      adapter.updateProject(ws, project.id, { name, target_languages }),
    onSuccess: () => {
      setEditing(false);
      invalidateProject();
      void queryClient.invalidateQueries({ queryKey: ["projects", ws] });
    },
  });

  // The change is pending until the project is read again, so the choice shows
  // what was picked and then what the server holds.
  const converge = useMutation({
    mutationFn: (converge_policy: ConvergePolicy) =>
      adapter.updateProject(ws, project.id, { converge_policy }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["project", ws, project.id] }),
  });
  const convergePolicy = converge.isPending
    ? converge.variables
    : (project.converge_policy ?? "on-push");

  const [archiving, setArchiving] = useState(false);
  const archive = useMutation({
    mutationFn: () => adapter.deleteProject(ws, project.id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["projects", ws] });
      void queryClient.invalidateQueries({ queryKey: ["archived-projects", ws] });
      void navigate({ to: "/$workspace", params: { workspace: ws }, search: allProjects });
    },
  });
  const failed = edit.error ?? converge.error ?? archive.error;

  const workflowEnabled = project.properties?.workflow_enabled !== "false";

  return (
    <SettingsPage page={t("General")} projectName={project.name}>
      {failed && (
        <ErrorNotice error={failed} title={t("Couldn't change the project")} variant="panel" />
      )}
      <Card className="gap-0 divide-y divide-border/50 px-4 py-1">
        <SettingsLink
          label={t("Name and languages")}
          action={t("Edit project")}
          onOpen={() => setEditing(true)}
        />
        <SettingsLink
          label={t("Archive")}
          action={t("Archive project")}
          onOpen={() => setArchiving(true)}
        />
      </Card>

      {/* Where content sits: the voice governing the project's point. */}
      <section>
        <SectionHeading className="mb-3" icon={<Compass size={14} />}>
          Where content sits
        </SectionHeading>
        <Card>
          <CardContent className="p-4">
            <VoiceBindingSelect
              value={project.properties?.voice_profile_id || undefined}
              options={voiceProfileOptions(voiceProfiles)}
              inheritLabel="Workspace default"
              help="Governs checks and scoring for this project's content. Streams and collections can override it."
              onChange={(next) => void setProperty("voice_profile_id", next ?? "")}
            />
          </CardContent>
        </Card>
      </section>

      {/* What runs, and what is skipped: the translator workflow and its gate. */}
      <section>
        <SectionHeading className="mb-3" icon={<Workflow size={14} />}>
          What runs, and what is skipped
        </SectionHeading>
        <Card>
          <CardContent className="p-4">
            <div className="border-b border-border/50">
              <SettingsRow
                label="When new content arrives"
                help="Covers a push, an uploaded file and a fetch from a connected site. Drafting uses AI."
              >
                <Select
                  value={convergePolicy}
                  onValueChange={(v) => converge.mutate(v as ConvergePolicy)}
                >
                  <SelectTrigger className="w-72 max-w-full" aria-label="When new content arrives">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="on-push">Draft translations at once</SelectItem>
                    <SelectItem value="manual">Wait until somebody starts a run</SelectItem>
                  </SelectContent>
                </Select>
                {project.settings_owner === "recipe" && (
                  <p className="mt-1.5 text-xs text-muted-foreground">
                    Set in kapi.yaml. The next kapi pull writes a change made here into the file.
                  </p>
                )}
              </SettingsRow>
            </div>
            <SettingsRow
              label="Translator workflow"
              help="Ask the reviewers of a language after AI has translated it. On by default; turn off to skip human review."
            >
              <Switch
                checked={workflowEnabled}
                onCheckedChange={(checked) =>
                  void setProperty("workflow_enabled", checked ? "true" : "false")
                }
                aria-label="Enable translator workflow"
              />
            </SettingsRow>
            {workflowEnabled && (
              <div className="border-t border-border/50">
                <SettingsRow
                  label="Mode"
                  help="Review: translators verify AI translations. Translate: translators work from source."
                >
                  <Select
                    value={project.properties?.workflow_mode ?? "review"}
                    onValueChange={(v) => void setProperty("workflow_mode", v)}
                  >
                    <SelectTrigger className="w-32" aria-label="Workflow mode">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="review">Review</SelectItem>
                      <SelectItem value="translate">Translate</SelectItem>
                    </SelectContent>
                  </Select>
                </SettingsRow>
                <SettingsRow
                  label="Source review gate"
                  help="Require source review before translation fan-out."
                >
                  <Switch
                    checked={project.properties?.workflow_source_review === "true"}
                    onCheckedChange={(checked) =>
                      void setProperty("workflow_source_review", checked ? "true" : "false")
                    }
                    aria-label="Enable source review gate"
                  />
                </SettingsRow>
              </div>
            )}
            <div className="border-t border-border/50">
              <SettingsRow
                label="When the AI prompt changes"
                help="What happens to unreviewed AI translations made with an older prompt. Ask shows how many there are and what translating them again costs."
              >
                <Select
                  value={project.properties?.redraft_on_contract_change || "ask"}
                  onValueChange={(v) => void setProperty("redraft_on_contract_change", v)}
                >
                  <SelectTrigger className="w-40" aria-label="When the AI prompt changes">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="ask">Ask</SelectItem>
                    <SelectItem value="never">Keep them</SelectItem>
                    <SelectItem value="always">Translate again</SelectItem>
                  </SelectContent>
                </Select>
              </SettingsRow>
            </div>
          </CardContent>
        </Card>
      </section>

      <ModelQualityCard ws={ws} projectId={project.id} />

      <ProjectFormDialog
        open={editing}
        onOpenChange={setEditing}
        editProject={project}
        workspaceLanguages={activeWorkspace.languages}
        onSubmit={edit.mutate}
      />
      <ConfirmDialog
        open={archiving}
        onOpenChange={setArchiving}
        title={t("Archive {project}", { project: project.name })}
        description={t(
          "You can restore it at any time from {workspace}'s settings, under General, Archived projects.",
          { workspace: activeWorkspace.name },
        )}
        confirmLabel={t("Archive")}
        variant="destructive"
        onConfirm={() => {
          setArchiving(false);
          archive.mutate();
        }}
      />
    </SettingsPage>
  );
}
