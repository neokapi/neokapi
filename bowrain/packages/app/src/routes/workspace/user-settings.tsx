import { t } from "@neokapi/i18n-react/runtime";
import { useEffect, useRef, useState, useCallback } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRouteContext, useSearch } from "@tanstack/react-router";
import {
  Button,
  Card,
  EmailSwitches,
  ErrorNotice,
  LicensesDialog,
  NotificationSettings,
  PageHeader,
  SectionHeading,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SettingLine,
  useWorkspace,
  useApi,
  type DigestSettingsDTO,
  type NotificationPreference,
  type NotificationPreferenceChange,
  type Workspace,
  PageContainer,
} from "@neokapi/ui";
import { getStoredUILocale, setUILocale, UI_LOCALES, type UILocale } from "../../i18n";
import { EmailRow } from "../../auth/EmailRow";
import { GitHubAccountRow } from "../../auth/GitHubAccountRow";
import { HandleRow } from "../../auth/HandleRow";
import { PasskeysRow } from "../../auth/PasskeysRow";
import { useAccountDeletion } from "../../auth/useAccountDeletion";
import { SettingsLink } from "./settings-page";
import { usePlatform } from "../../platform";
import { UsageDataRow } from "../../usage-data";
import { FieldsShape } from "@neokapi/ui-primitives";

/** The licenses a desktop app holds. The web app has none of its own to show. */
function LicensesRow() {
  const [open, setOpen] = useState(false);
  return (
    <SettingLine
      label="Licenses"
      help={t("The license of this app, and of the open source software in it.")}
      action={
        <Button
          size="sm"
          variant="outline"
          aria-label="Show licenses"
          onClick={() => setOpen(true)}
        >
          Show
        </Button>
      }
    >
      <LicensesDialog open={open} onOpenChange={setOpen} />
    </SettingLine>
  );
}

/**
 * UI-language picker. Persists the choice per browser/app install (see
 * src/i18n.ts) and applies it live — the neokapi-i18n store re-renders the tree
 * from BowrainApp's useNeokapi() subscription. The pseudo locales are offered
 * only in dev builds, for layout and coverage verification; `qpa`, which the
 * dogfood loop drafts, is offered in the dogfood workspace too.
 */
/** The workspace this repository's own content converges in (kapi.yaml). */
const DOGFOOD_WORKSPACE = "bowrain-hq";

function LanguageRow() {
  const [locale, setLocale] = useState<UILocale>(() => getStoredUILocale());
  const { activeWorkspace } = useWorkspace();

  const handleChange = useCallback((next: string) => {
    setLocale(next as UILocale);
    void setUILocale(next as UILocale);
  }, []);

  const options: Array<{ value: UILocale; label: string }> = [...UI_LOCALES];
  if (import.meta.env.DEV || locale === "qps") {
    options.push({ value: "qps", label: "Pseudo (qps)" });
  }
  if (import.meta.env.DEV || locale === "qpa" || activeWorkspace?.slug === DOGFOOD_WORKSPACE) {
    options.push({ value: "qpa", label: "Pseudo (AI)" });
  }

  return (
    <SettingLine
      label="Language"
      help={t("Untranslated text falls back to English.")}
      htmlFor="interface-language"
      action={
        <Select value={locale} onValueChange={handleChange}>
          <SelectTrigger id="interface-language" className="w-56" aria-label="Interface language">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {options.map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      }
    />
  );
}

/** What one workspace tells the person by email, and when. */
function WorkspaceEmails({ workspace, many }: { workspace: Workspace; many: boolean }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const { slug } = workspace;

  const queryKey = ["notificationPreferences", slug];
  const { data, error } = useQuery({
    queryKey,
    queryFn: () => api.getNotificationPreferences(slug),
  });
  // A switch moves at once. The changes go to the server one after another, and
  // the page reads what it holds when the last of them is through.
  const change = useMutation({
    mutationKey: queryKey,
    scope: { id: queryKey.join("/") },
    mutationFn: (to: NotificationPreferenceChange) => api.updateNotificationPreferences(slug, [to]),
    onMutate: async (to) => {
      await queryClient.cancelQueries({ queryKey });
      queryClient.setQueryData<{ preferences: NotificationPreference[] }>(queryKey, (was) => ({
        preferences: (was?.preferences ?? []).map((p) =>
          p.category === to.category ? { ...p, channels: { ...p.channels, ...to.channels } } : p,
        ),
      }));
    },
    onSettled: () => {
      if (queryClient.isMutating({ mutationKey: queryKey }) === 1)
        return queryClient.invalidateQueries({ queryKey });
    },
  });
  const preferences = data?.preferences ?? [];
  const sendsNone = preferences.length > 0 && preferences.every((p) => p.sends_email === false);

  const [digest, setDigest] = useState<DigestSettingsDTO | null>(null);
  const [savingDigest, setSavingDigest] = useState(false);
  useEffect(() => {
    let cancelled = false;
    void api.getDigestSettings(slug).then((ds) => {
      if (!cancelled) setDigest(ds);
    });
    return () => {
      cancelled = true;
    };
  }, [api, slug]);
  const changeDigest = useCallback(
    async (updated: DigestSettingsDTO) => {
      setDigest(updated);
      setSavingDigest(true);
      try {
        setDigest(await api.updateDigestSettings(slug, updated));
      } finally {
        setSavingDigest(false);
      }
    },
    [api, slug],
  );

  // An email's own link to this page asks for its switches. The heading above
  // them names the workspace the email came from.
  const { show } = useSearch({ strict: false }) as { show?: string };
  const section = useRef<HTMLElement>(null);
  const ready = data !== undefined;
  useEffect(() => {
    if (ready && show === "emails") section.current?.scrollIntoView();
  }, [ready, show]);

  return (
    <section ref={section} className="scroll-mt-6 space-y-4">
      <div>
        <SectionHeading>Emails from {workspace.name}</SectionHeading>
        {many && !sendsNone && (
          <p className="mt-1 text-sm text-muted-foreground">Each workspace has its own settings.</p>
        )}
      </div>
      {error && (
        <ErrorNotice title="Couldn't read your email settings" error={error} variant="panel" />
      )}
      {change.error && (
        <ErrorNotice title="Couldn't save the change" error={change.error} variant="panel" />
      )}
      {sendsNone ? (
        <p className="text-sm">This server sends no emails.</p>
      ) : (
        <Card className="gap-0 divide-y divide-border/50 px-4 py-1">
          <EmailSwitches
            preferences={preferences}
            onChange={(category, email) => change.mutate({ category, channels: { email } })}
          />
          {digest ? (
            <NotificationSettings settings={digest} onChange={changeDigest} saving={savingDigest} />
          ) : (
            <FieldsShape rows={2} />
          )}
        </Card>
      )}
    </section>
  );
}

export function UserSettingsRoute() {
  const { activeWorkspace, workspaces } = useWorkspace();
  const platform = usePlatform();
  const openDeletion = useAccountDeletion();
  const { serverMode } = useRouteContext({ strict: false });

  useEffect(() => {
    document.title = "User Settings · Bowrain";
  }, []);

  return (
    <PageContainer width="standard" className="space-y-6">
      <PageHeader title="User Settings" />
      <Card className="gap-0 divide-y divide-border/50 px-4 py-1">
        <EmailRow />
        <HandleRow />
        <PasskeysRow />
        <GitHubAccountRow />
        <LanguageRow />
        <UsageDataRow />
        {platform.kind === "desktop" && <LicensesRow />}
      </Card>
      {activeWorkspace && (
        <WorkspaceEmails
          key={activeWorkspace.slug}
          workspace={activeWorkspace}
          many={workspaces.length > 1}
        />
      )}
      {serverMode === "server" && (
        <Card className="px-4 py-1">
          <SettingsLink
            label={t("Delete account")}
            action={t("Delete…")}
            destructive
            onOpen={openDeletion}
          />
        </Card>
      )}
    </PageContainer>
  );
}
