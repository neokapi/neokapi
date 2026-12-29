import { useCallback, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArchivedProjectsView,
  ConfirmDialog,
  ErrorNotice,
  useWorkspace,
  useApi,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { archivedProjectsQueryOptions } from "../../queries";
import { SettingsPage, useSettingsTrail } from "./settings-page";

export function ArchivedProjectsRoute() {
  const { activeWorkspace } = useWorkspace();
  const adapter = useApi();
  const queryClient = useQueryClient();
  const ws = activeWorkspace?.slug ?? "";

  const page = t("Archived projects");
  useSettingsTrail(page);

  const { data: projects, isFetching } = useQuery({
    ...archivedProjectsQueryOptions(adapter, ws),
    enabled: !!ws,
  });

  const [failure, setFailure] = useState<{ title: string; error: unknown } | null>(null);
  const handleRestore = useCallback(
    async (id: string) => {
      setFailure(null);
      try {
        await adapter.restoreProject(ws, id);
      } catch (error) {
        setFailure({ title: t("The project could not be restored"), error });
        return;
      }
      void queryClient.invalidateQueries({ queryKey: ["archived-projects", ws] });
      void queryClient.invalidateQueries({ queryKey: ["projects", ws] });
    },
    [ws, adapter, queryClient],
  );

  const [deleteProjectId, setDeleteProjectId] = useState<string | null>(null);
  const confirmPermanentlyDelete = useCallback(async () => {
    if (!deleteProjectId) return;
    setFailure(null);
    try {
      await adapter.permanentlyDeleteProject(ws, deleteProjectId);
    } catch (error) {
      setFailure({ title: t("The project could not be deleted"), error });
      return;
    } finally {
      setDeleteProjectId(null);
    }
    void queryClient.invalidateQueries({ queryKey: ["archived-projects", ws] });
  }, [ws, adapter, deleteProjectId, queryClient]);

  return (
    <SettingsPage page={page}>
      {failure && <ErrorNotice title={failure.title} error={failure.error} className="mb-4" />}
      <ArchivedProjectsView
        projects={projects ?? []}
        loading={isFetching}
        onRestoreProject={handleRestore}
        onPermanentlyDelete={setDeleteProjectId}
      />

      <ConfirmDialog
        open={deleteProjectId !== null}
        onOpenChange={(v) => {
          if (!v) setDeleteProjectId(null);
        }}
        title="Permanently delete project"
        description="This deletes the project with its content, translations and decisions. The terms and the content memory of the workspace stay. You cannot undo it."
        confirmLabel="Delete permanently"
        variant="destructive"
        onConfirm={confirmPermanentlyDelete}
      />
    </SettingsPage>
  );
}
