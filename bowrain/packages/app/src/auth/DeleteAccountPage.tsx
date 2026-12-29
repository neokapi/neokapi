import { useEffect, useId, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Alert,
  AlertDescription,
  ApiError,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ErrorNotice,
  Goes,
  GoesList,
  Input,
  Label,
  PageContainer,
  paidMonth,
  useApi,
  type AccountDeletion,
  type AccountWorkspace,
} from "@neokapi/ui";
import { formatList, RowsShape } from "@neokapi/ui-primitives";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";

const DOCS_URL = "https://bowrain.cloud/docs/server/security-and-privacy#delete-your-account";

/** Why an account was not deleted after the fresh sign-in, as the server returns it. */
export type AccountDeletionProblem =
  | "not_confirmed"
  | "another_person"
  | "workspaces_changed"
  | "failed";

function problemText(problem: string, email: string | undefined): string {
  switch (problem as AccountDeletionProblem) {
    case "not_confirmed":
      return t("Nothing is deleted. Sign in to confirm.");
    case "another_person":
      return t("Nothing is deleted. Sign in as {email}.", { email: email ?? "" });
    case "workspaces_changed":
      return t("Your workspaces changed. Read the list again.");
    default:
      return t("The deletion did not finish. Try again.");
  }
}

/**
 * The end of an account: what goes, what stays, and what the person does first. The
 * account is deleted after a fresh sign-in, which the server returns the address of.
 */
export function DeleteAccountPage({
  problem,
  onCancel,
  leave = (url) => window.location.assign(url),
}: {
  /** Why the last attempt did not delete the account. */
  problem?: string;
  onCancel: () => void;
  /** Opens the address of the fresh sign-in. */
  leave?: (url: string) => void;
}) {
  const api = useApi();
  const id = useId();
  const [typed, setTyped] = useState("");
  const deletion = useQuery({
    queryKey: ["account-deletion"],
    queryFn: () => api.getAccountDeletion(),
    // It is what the person confirms, so it is read again each time.
    staleTime: 0,
    gcTime: 0,
  });
  const { data, refetch } = deletion;
  const confirm = useMutation({
    mutationFn: ({ email, workspaces }: AccountDeletion) =>
      api.deleteAccount(
        email,
        workspaces.filter((w) => w.fate === "deleted").map((w) => w.id),
      ),
    onSuccess: ({ sign_in_url }) => leave(sign_in_url),
  });
  // The browser's Back button can show this page as it was left, with its button off.
  const { reset } = confirm;
  useEffect(() => {
    const back = (e: PageTransitionEvent) => {
      if (e.persisted) reset();
    };
    window.addEventListener("pageshow", back);
    return () => window.removeEventListener("pageshow", back);
  }, [reset]);
  const changed = confirm.error instanceof ApiError && confirm.error.status === 409;
  useEffect(() => {
    if (changed) void refetch();
  }, [changed, refetch]);

  const blocks = data?.workspaces.filter((w) => w.fate === "blocks") ?? [];
  const matches = !!data && typed.trim().toLowerCase() === data.email.toLowerCase();
  const busy = confirm.isPending || confirm.isSuccess;
  const said = changed ? "workspaces_changed" : confirm.isIdle ? problem : undefined;

  return (
    <PageContainer width="narrow" className="py-16">
      <Card>
        <CardHeader>
          <CardTitle>{t("Delete your account?")}</CardTitle>
          <CardDescription>
            {blocks.length > 0
              ? t("First hand over or delete these workspaces.")
              : t("You cannot undo this.")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              if (matches && !busy) confirm.mutate(data);
            }}
          >
            {said && (
              <Alert variant="destructive">
                <AlertDescription>{problemText(said, data?.email)}</AlertDescription>
              </Alert>
            )}
            {deletion.error && (
              <ErrorNotice
                title={t("Couldn't read your account")}
                error={deletion.error}
                variant="panel"
              />
            )}
            {confirm.error && !changed && (
              <ErrorNotice
                title={t("Couldn't delete your account")}
                error={confirm.error}
                variant="panel"
              />
            )}
            {!data && !deletion.error && <RowsShape rows={2} />}
            {blocks.length > 0 && (
              <GoesList>
                {blocks.map((w) => (
                  <Blocks key={w.id} workspace={w} />
                ))}
              </GoesList>
            )}
            {data && blocks.length === 0 && (
              <>
                <WhatGoes deletion={data} />
                <div className="grid gap-2">
                  <Label htmlFor={id}>{t("Type {email} to confirm", { email: data.email })}</Label>
                  <Input
                    id={id}
                    type="email"
                    value={typed}
                    onChange={(e) => setTyped(e.target.value)}
                    autoComplete="off"
                    autoCapitalize="none"
                    disabled={busy}
                  />
                  <p className="text-xs text-muted-foreground">
                    {t("You sign in once more to finish.")}
                  </p>
                </div>
              </>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <a
                className="text-sm text-muted-foreground underline"
                href={DOCS_URL}
                target="_blank"
                rel="noopener noreferrer"
              >
                {t("What stays, and why")}
              </a>
              <div className="ml-auto flex gap-2">
                <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
                  {t("Cancel")}
                </Button>
                {blocks.length === 0 && (
                  <Button type="submit" variant="destructive" disabled={!matches || busy}>
                    {t("Delete account")}
                  </Button>
                )}
              </div>
            </div>
          </form>
        </CardContent>
      </Card>
    </PageContainer>
  );
}

function WhatGoes({ deletion }: { deletion: AccountDeletion }) {
  const { locale } = useNeokapi();
  const gone = deletion.workspaces.filter((w) => w.fate === "deleted");
  const left = deletion.workspaces.filter((w) => w.fate === "left");
  const automated = left.filter((w) => w.api_token);
  const names = (list: AccountWorkspace[]) =>
    formatList(
      list.map((w) => w.name),
      { uiLocale: locale },
    );
  return (
    <GoesList>
      <Goes what={t("Your profile")} means={t("Deleted, with settings and API tokens.")} />
      {gone.map((w) => (
        <Goes key={w.id} what={w.name} means={t("Deleted. You are the only member.")} />
      ))}
      {gone
        .filter((w) => w.subscribed)
        .map((w) => (
          <Goes
            key={w.id}
            what={t("Subscription of {workspace}", { workspace: w.name })}
            means={paidMonth()}
          />
        ))}
      {left.length > 0 && (
        <Goes what={names(left)} means={t("Stays. Your name becomes “Former member”.")} />
      )}
      {automated.length > 0 && (
        <Goes
          what={t("Your API tokens in {workspaces}", { workspaces: names(automated) })}
          means={t("Deleted. Automation that uses them stops.")}
        />
      )}
      {deletion.sign_in_stays && (
        <Goes
          what={t("Your sign-in")}
          means={t("Stays. Bowrain can't delete it.")}
          action={
            deletion.account_url && (
              <Open href={deletion.account_url} away>
                {t("Open your sign-in")}
              </Open>
            )
          }
        />
      )}
    </GoesList>
  );
}

function Blocks({ workspace }: { workspace: AccountWorkspace }) {
  const settings = `/${encodeURIComponent(workspace.slug)}/settings`;
  return (
    <Goes
      what={workspace.name}
      means={t("{count, plural, one {# other member} other {# other members}}", {
        count: workspace.other_members,
      })}
      action={
        <>
          <Open href={`${settings}/people`}>{t("Hand over")}</Open>
          <Open href={settings}>{t("Delete…")}</Open>
        </>
      }
    />
  );
}

function Open({ href, away, children }: { href: string; away?: boolean; children: ReactNode }) {
  return (
    <Button asChild size="sm" variant="outline">
      <a href={href} {...(away && { target: "_blank", rel: "noopener noreferrer" })}>
        {children}
      </a>
    </Button>
  );
}

/** The last page: the person has no session any more. */
export function AccountDeletedPage() {
  return (
    <PageContainer width="narrow" className="py-16">
      <Card>
        <CardHeader>
          <CardTitle>{t("Your account is deleted")}</CardTitle>
          <CardDescription>{t("You can close this page.")}</CardDescription>
        </CardHeader>
      </Card>
    </PageContainer>
  );
}
