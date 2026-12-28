import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, ErrorNotice, Loader2, SettingLine, Skeleton, useApi } from "@neokapi/ui";

export const githubAccountQueryKey = ["auth", "me", "github"] as const;

/**
 * GitHubAccountRow links the user's GitHub account. A member who manages a
 * project and linked their account turns AI drafting on in a pull request
 * preview by adding the `bowrain:draft` label; a label from an account
 * nobody linked turns nothing on.
 */
export function GitHubAccountRow() {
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
  if (data && !data.available && !data.linked) return null;

  return (
    <SettingLine
      label="GitHub account"
      help={
        <>
          On a project you manage, the <code>bowrain:draft</code> label on a pull request starts AI
          drafting in its preview. The label works only from a linked account.
        </>
      }
      value={
        account.isPending ? (
          <Skeleton className="h-4 w-24" />
        ) : data?.linked ? (
          <span translate="no">@{data.login}</span>
        ) : (
          data && <span className="text-muted-foreground">Not linked</span>
        )
      }
      action={
        data?.linked ? (
          <Button
            variant="outline"
            size="sm"
            aria-label="Unlink GitHub account"
            disabled={unlink.isPending}
            onClick={() => unlink.mutate()}
          >
            {unlink.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            Unlink
          </Button>
        ) : (
          data && (
            <Button
              variant="outline"
              size="sm"
              aria-label="Link GitHub account"
              disabled={link.isPending}
              onClick={() => link.mutate()}
            >
              {link.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              Link
            </Button>
          )
        )
      }
    >
      {account.isError ? (
        <ErrorNotice
          title="Could not read your GitHub account"
          error={account.error}
          variant="inline"
        />
      ) : (
        (link.isError || unlink.isError) && (
          <ErrorNotice
            title="GitHub account not changed"
            error={link.error ?? unlink.error}
            variant="inline"
          />
        )
      )}
    </SettingLine>
  );
}
