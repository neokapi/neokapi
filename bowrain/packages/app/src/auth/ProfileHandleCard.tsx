import { useQuery } from "@tanstack/react-query";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  useApi,
  useWorkspace,
  type Workspace,
} from "@neokapi/ui";
import { workspacesQueryOptions } from "../queries";

/** The address of the person's own workspace, which the server does not change. */
export function ProfileHandleCard() {
  const api = useApi();
  const { workspaces } = useWorkspace();
  const { data: live } = useQuery(workspacesQueryOptions(api));
  const all: Workspace[] = live ?? workspaces ?? [];
  const personal = all.find((w) => w.type === "personal");
  if (!personal) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle>Handle</CardTitle>
        <CardDescription>
          The address of your personal workspace. It cannot be changed at the moment.
        </CardDescription>
      </CardHeader>
      <CardContent className="text-sm" translate="no">
        <div className="font-medium">{personal.slug}</div>
        <code className="text-xs text-muted-foreground">app.bowrain.cloud/{personal.slug}</code>
      </CardContent>
    </Card>
  );
}
