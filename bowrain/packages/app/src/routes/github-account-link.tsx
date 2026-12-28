import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  Card,
  CircleCheck,
  ErrorNotice,
  GitPullRequest,
  Loader2,
  PageContainer,
  useApi,
} from "@neokapi/ui";
import { currentUserQueryOptions, workspacesQueryOptions } from "../queries";

/** The state prefix of a GitHub account link, as the server sends it. */
export const GITHUB_LINK_STATE_PREFIX = "link.";

/**
 * GitHubAccountLinkReturn finishes linking the user's GitHub account. GitHub
 * returns here, to the page its sign-in shares with installation setup, with
 * the code and the state the settings page started from; the server links
 * the account the code proves, to the user the state names.
 */
export function GitHubAccountLinkReturn({ code, state }: { code: string; state: string }) {
  const api = useApi();
  const linked = useQuery({
    queryKey: ["github-account-link", code],
    queryFn: () => api.linkGitHubAccount(code, state),
    retry: false,
    staleTime: Infinity,
  });
  const user = useQuery(currentUserQueryOptions(api));
  const workspaces = useQuery(workspacesQueryOptions(api));
  // The settings are the same under every workspace. A person without one of
  // their own opens them under the first they are in.
  const home = user.isPending ? undefined : user.data?.handle || workspaces.data?.[0]?.slug;

  return (
    <PageContainer width="narrow" className="pt-12">
      <Card className="space-y-4 p-8">
        <div className="flex items-center gap-3">
          <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-primary/10">
            <GitPullRequest className="h-5 w-5 text-primary" />
          </div>
          <h1 className="text-xl font-semibold leading-tight">Link your GitHub account</h1>
        </div>
        {linked.isPending && (
          <div className="flex justify-center py-8">
            <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
          </div>
        )}
        {linked.isSuccess && (
          <p className="flex items-center gap-2 text-sm">
            <CircleCheck className="h-4 w-4 text-primary" />
            Linked to <span className="font-medium">@{linked.data.login}</span>.
          </p>
        )}
        {linked.isError && (
          <ErrorNotice
            title="Your GitHub account is not linked"
            error={linked.error}
            variant="inline"
          />
        )}
        {!linked.isPending && home && (
          <Link
            to="/$workspace/user-settings"
            params={{ workspace: home }}
            className="text-sm font-medium text-primary underline-offset-4 hover:underline"
          >
            Back to account settings
          </Link>
        )}
      </Card>
    </PageContainer>
  );
}
