import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ErrorNotice,
  Loader2,
  useApi,
} from "@neokapi/ui";

export const githubAccountQueryKey = ["auth", "me", "github"] as const;

/**
 * GitHubAccountCard links the user's GitHub account. A member who manages a
 * project and linked their account turns AI drafting on in a pull request
 * preview by adding the `bowrain:draft` label; a label from an account
 * nobody linked turns nothing on.
 */
export function GitHubAccountCard() {
  const api = useApi();
  const queryClient = useQueryClient();
  const account = useQuery({
    queryKey: githubAccountQueryKey,
    queryFn: () => api.getGitHubAccount(),
  });
  const link = useMutation({
    mutationFn: () => api.githubAccountLinkUrl(),
    onSuccess: ({ url }) => {
      window.location.assign(url);
    },
  });
  const unlink = useMutation({
    mutationFn: () => api.unlinkGitHubAccount(),
    onSuccess: (next) => queryClient.setQueryData(githubAccountQueryKey, next),
  });

  const data = account.data;
  if (account.isPending || (data && !data.available && !data.linked)) {
    return null;
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>GitHub account</CardTitle>
        <CardDescription>
          On a project you manage, adding the <code>bowrain:draft</code> label to a pull request
          turns AI drafting on in its preview. Bowrain recognises the label only from your linked
          account.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {account.isError && (
          <ErrorNotice
            title="Could not read your GitHub account"
            error={account.error}
            variant="inline"
          />
        )}
        {data?.linked ? (
          <div className="flex items-center justify-between gap-4">
            <span className="text-sm">
              Linked to <span className="font-medium">@{data.login}</span>
            </span>
            <Button
              variant="outline"
              size="sm"
              disabled={unlink.isPending}
              onClick={() => unlink.mutate()}
            >
              {unlink.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              Unlink
            </Button>
          </div>
        ) : (
          data && (
            <Button size="sm" disabled={link.isPending} onClick={() => link.mutate()}>
              {link.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              Link GitHub account
            </Button>
          )
        )}
        {(link.isError || unlink.isError) && (
          <ErrorNotice
            title="GitHub account not changed"
            error={link.error ?? unlink.error}
            variant="inline"
          />
        )}
      </CardContent>
    </Card>
  );
}
