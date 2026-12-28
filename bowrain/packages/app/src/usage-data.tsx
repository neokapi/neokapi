import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ErrorNotice,
  UsageDataQuestion,
  UsageDataSetting,
  useApi,
  type UsageData,
  type User,
} from "@neokapi/ui";
import { usePlatform, type PlatformAdapter } from "./platform";
import { currentUserQueryOptions } from "./queries";

/**
 * Makes the app follow the answer of the account it just read: usage data runs
 * after a yes. Without one, and with nobody signed in, it stops and nothing of
 * it stays in the browser.
 */
export function followUsageAnswer(
  analytics: PlatformAdapter["analytics"],
  user: User | null | undefined,
): void {
  if (user?.usage_data?.allowed) analytics?.start(user.id);
  else analytics?.stop();
}

/** Whether this sign-in of the account shows the question, as the server recorded it. */
const askKey = (account: string | undefined) => ["usageData", "ask", account] as const;

/** The account's answer, and how the person changes it. */
function useUsageData() {
  const api = useApi();
  const { analytics } = usePlatform();
  const queryClient = useQueryClient();
  const account = currentUserQueryOptions(api);
  const { data: user } = useQuery(account);

  const answer = useMutation({
    mutationFn: (allowed: boolean) => api.answerUsageData(allowed),
    onMutate: async (allowed) => {
      // A no counts at once, also when the server is slow to confirm it.
      if (!allowed) analytics?.stop();
      await queryClient.cancelQueries({ queryKey: account.queryKey });
    },
    onSuccess: (usage_data: UsageData) => {
      const answered = queryClient.setQueryData(
        account.queryKey,
        (was) => was && { ...was, usage_data },
      );
      followUsageAnswer(analytics, answered);
      queryClient.setQueryData(askKey(user?.id), false);
    },
  });

  const usage = user?.usage_data;
  // Nothing sends usage data on an instance without a key, so there is nothing
  // to ask or to change.
  const sent = usage !== undefined && (usage.server_sends || analytics?.available === true);
  return { account: user?.id, usage, sent, answer };
}

/**
 * The question on the pages of a workspace, in the sign-ins that may show it.
 * It stays until the person answers, here or in another tab, or closes it, and
 * signing out empties the cache.
 *
 * `ask` of the account only starts the request that records the question. From
 * then on the account has `ask: false` for this sign-in, so what is shown
 * depends on the result of that request. The request runs once: a second one in
 * the same sign-in returns false, so no invalidation may repeat it.
 */
export function UsageDataPrompt() {
  const api = useApi();
  const platform = usePlatform();
  const queryClient = useQueryClient();
  const { account, usage, sent, answer } = useUsageData();
  const { data: shown = false } = useQuery({
    queryKey: askKey(account),
    queryFn: async () => (await api.askUsageData()).ask,
    enabled: sent && usage?.ask === true,
    staleTime: "static",
    gcTime: Infinity,
    retry: false,
  });
  if (!sent || !shown || usage?.allowed !== null) return null;

  return (
    <UsageDataQuestion
      onAnswer={(allowed) => answer.mutate(allowed)}
      onClose={() => queryClient.setQueryData(askKey(account), false)}
      openExternal={(url) => platform.openExternal(url)}
      error={
        answer.error && (
          <ErrorNotice
            title="Your answer could not be saved"
            error={answer.error}
            variant="inline"
          />
        )
      }
    />
  );
}

/** The same answer in the account settings. */
export function UsageDataCard() {
  const platform = usePlatform();
  const { usage, sent, answer } = useUsageData();
  if (!sent) return null;

  return (
    <UsageDataSetting
      allowed={answer.isPending ? answer.variables : usage?.allowed === true}
      onChange={(allowed) => answer.mutate(allowed)}
      openExternal={(url) => platform.openExternal(url)}
      error={
        answer.error && (
          <ErrorNotice
            title="Your choice could not be saved"
            error={answer.error}
            variant="inline"
          />
        )
      }
    />
  );
}
