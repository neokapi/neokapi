import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  CreateWorkspaceDialog,
  useApi,
  type Workspace,
} from "@neokapi/ui";
import { currentUserQueryOptions } from "../queries";
import { useUIStore } from "../stores/ui-store";
import { useSignOut } from "../useSignOut";
import { useAccountDeletion } from "../auth/useAccountDeletion";

/** Without a session, the start page opens the sign-in page. */
const toSignIn = () => window.location.assign("/");

/** The start page of a person who left or deleted their last workspace. */
export function NoWorkspacePage() {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { data: user } = useQuery(currentUserQueryOptions(api));
  const [creating, setCreating] = useState(false);
  const signOut = useSignOut(toSignIn);
  const openDeletion = useAccountDeletion();

  const open = async (ws: Workspace) => {
    setCreating(false);
    useUIStore.getState().setLastWorkspaceSlug(ws.slug);
    await queryClient.refetchQueries({ queryKey: ["workspaces"] });
    void navigate({ to: "/$workspace", params: { workspace: ws.slug } });
  };

  return (
    <main
      data-sensitive=""
      className="flex h-screen items-center justify-center bg-background p-4 text-foreground"
    >
      <Card className="w-full max-w-md">
        <CardHeader className="text-center">
          <CardTitle className="text-xl font-semibold">{t("You have no workspace")}</CardTitle>
          <p className="text-sm text-muted-foreground">
            {t("Create one. To join a team, open the link in your invitation.")}
          </p>
        </CardHeader>
        <CardContent className="flex flex-col gap-2">
          <Button onClick={() => setCreating(true)}>{t("Create a workspace")}</Button>
          <Button variant="ghost" onClick={() => void signOut()}>
            {t("Sign out")}
          </Button>
          <Button variant="ghost" onClick={openDeletion}>
            {t("Delete account")}
          </Button>
          {user?.email && (
            <p className="text-center text-xs text-muted-foreground">
              {t("You are signed in as {email}.", { email: user.email })}
            </p>
          )}
        </CardContent>
      </Card>
      <CreateWorkspaceDialog
        open={creating}
        onOpenChange={setCreating}
        onCreate={(ws) => void open(ws)}
      />
    </main>
  );
}
