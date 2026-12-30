import type { ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  ErrorNotice,
  useApi,
  type Terms,
} from "@neokapi/ui";
import { useAccountDeletion } from "./auth/useAccountDeletion";
import { usePlatform } from "./platform";
import { currentUserQueryOptions } from "./queries";

/** A link to the terms or to the privacy policy. A desktop app opens it in the browser. */
export function LegalLink({ href, children }: { href: string; children: ReactNode }) {
  const platform = usePlatform();
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener"
      className="text-primary underline underline-offset-2"
      onClick={(event) => {
        if (platform.kind === "web") return;
        event.preventDefault();
        platform.openExternal(href);
      }}
    >
      {children}
    </a>
  );
}

/** The terms of this server while the signed-in person has not accepted them. */
export function useUnacceptedTerms(enabled = true): Terms | undefined {
  const { data: user } = useQuery({ ...currentUserQueryOptions(useApi()), enabled });
  return user?.terms && !user.terms.accepted ? user.terms : undefined;
}

/**
 * What a person without an acceptance sees in place of a workspace: somebody who came with
 * an invitation, or whose account is older than the terms. The welcome page has the same
 * terms beside its button.
 */
export function AcceptTermsPage({ terms, onSignOut }: { terms: Terms; onSignOut: () => void }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const account = currentUserQueryOptions(api);
  const openDeletion = useAccountDeletion();
  const accept = useMutation({
    mutationFn: () => api.acceptTerms(terms.version),
    onSuccess: (accepted) =>
      queryClient.setQueryData(account.queryKey, (was) => was && { ...was, terms: accepted }),
    // A new version can be the reason, and the page then links to it.
    onError: () => queryClient.invalidateQueries({ queryKey: account.queryKey }),
  });
  return (
    <main className="flex h-screen items-center justify-center bg-background p-4 text-foreground">
      <Card className="w-full max-w-md">
        <CardHeader className="text-center">
          <CardTitle className="text-xl font-semibold">Accept the terms of service</CardTitle>
          <p className="text-sm text-muted-foreground">
            Read the <LegalLink href={terms.url}>terms of service</LegalLink> of {terms.version} and
            the <LegalLink href={terms.privacy_url}>privacy policy</LegalLink>.
          </p>
        </CardHeader>
        <CardContent className="flex flex-col gap-2">
          {accept.error && (
            <ErrorNotice
              title="The terms were not accepted"
              error={accept.error}
              variant="inline"
            />
          )}
          <Button disabled={accept.isPending} onClick={() => accept.mutate()}>
            I accept the terms
          </Button>
          <Button variant="ghost" onClick={onSignOut}>
            Sign out
          </Button>
          <Button variant="ghost" onClick={openDeletion}>
            Delete account
          </Button>
        </CardContent>
      </Card>
    </main>
  );
}
