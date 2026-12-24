import { useCallback, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArchivedProjectsView, ConfirmDialog, useWorkspace, useApi } from "@neokapi/ui";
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

  const handleRestore = useCallback(
    async (id: string) => {
      await adapter.restoreProject(ws, id);
      void queryClient.invalidateQueries({ queryKey: ["archived-projects", ws] });
      void queryClient.invalidateQueries({ queryKey: ["projects", ws] });
    },
    [ws, adapter, queryClient],
  );

  const [deleteProjectId, setDeleteProjectId] = useState<string | null>(null);
  const confirmPermanentlyDelete = useCallback(async () => {
    if (!deleteProjectId) return;
    await adapter.permanentlyDeleteProject(ws, deleteProjectId);
    setDeleteProjectId(null);
    void queryClient.invalidateQueries({ queryKey: ["archived-projects", ws] });
  }, [ws, adapter, deleteProjectId, queryClient]);

  return (
    <SettingsPage page={page}>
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
        description="This project and all its data will be permanently deleted. This action cannot be undone."
        confirmLabel="Delete permanently"
        variant="destructive"
        onConfirm={confirmPermanentlyDelete}
      />
    </SettingsPage>
  );
}
