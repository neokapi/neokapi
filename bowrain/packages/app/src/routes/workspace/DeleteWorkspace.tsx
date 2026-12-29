import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { t } from "@neokapi/i18n-react/runtime";
import { Card, DeleteWorkspaceDialog, useApi, type Workspace } from "@neokapi/ui";
import { useUIStore } from "../../stores/ui-store";
import { SettingsLink } from "./settings-page";

/** The end of a workspace, for an owner: the button, and the confirmation. */
export function DeleteWorkspace({ workspace }: { workspace: Workspace }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [asking, setAsking] = useState(false);
  const deletion = useQuery({
    queryKey: ["workspace-deletion", workspace.slug],
    queryFn: () => api.getWorkspaceDeletion(workspace.slug),
    enabled: asking,
    // It is what the owner confirms, so it is read again each time.
    staleTime: 0,
    gcTime: 0,
  });
  const remove = useMutation({
    mutationFn: (name: string) => api.deleteWorkspace(workspace.slug, name),
    onSuccess: async () => {
      useUIStore.getState().setLastWorkspaceSlug(null);
      // The start page opens another workspace, or the page to create one.
      await queryClient.refetchQueries({ queryKey: ["workspaces"] });
      await navigate({ to: "/", replace: true });
    },
  });

  return (
    <Card className="px-4 py-1">
      <SettingsLink
        label={t("Delete workspace")}
        action={t("Delete…")}
        destructive
        onOpen={() => {
          remove.reset();
          setAsking(true);
        }}
      />
      <DeleteWorkspaceDialog
        deletion={deletion.data}
        open={asking}
        pending={remove.isPending}
        error={deletion.error ?? remove.error}
        onConfirm={(name) => remove.mutate(name)}
        onClose={() => setAsking(false)}
      />
    </Card>
  );
}
