import { useEffect, useRef, useState, useCallback } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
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
  Switch,
  useWorkspace,
  useApi,
  type DigestSettingsDTO,
  type NotificationPreference,
  type NotificationPreferenceChange,
  type Workspace,
  PageContainer,
} from "@neokapi/ui";
import { getStoredUILocale, setUILocale, UI_LOCALES, type UILocale } from "../../i18n";
import { ProfileEmailCard } from "../../auth/ProfileEmailCard";
import { ProfileHandleCard } from "../../auth/ProfileHandleCard";
import { SecurityCard } from "../../auth/SecurityCard";
import { GitHubAccountCard } from "../../auth/GitHubAccountCard";
import { usePlatform, type PlatformAdapter } from "../../platform";

/**
 * Usage-statistics toggle for local clients (decision D1). Rendered only when
 * the shell exposes the telemetry opt-out through the platform seam (the
 * desktop does; the web omits it — the cloud app is covered by the privacy
 * policy, not a client-side toggle).
 */
type TelemetryOptOut = NonNullable<NonNullable<PlatformAdapter["analytics"]>["optOut"]>;

function TelemetryCard({ optOut }: { optOut: TelemetryOptOut }) {
  const [enabled, setEnabled] = useState(() => optOut.enabled());
  return (
    <Card>
      <CardHeader>
        <CardTitle>Usage statistics</CardTitle>
        <CardDescription>
          Which pages and functions you use, linked to the number of your account, without your name
          or email address. Your texts, file names and project names are never sent.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex items-center justify-between">
        <span className="text-sm">Send usage statistics</span>
        <Switch
          checked={enabled}
          onCheckedChange={(checked) => {
            optOut.setEnabled(checked);
            setEnabled(checked);
          }}
        />
      </CardContent>
    </Card>
  );
}

/** The licenses a desktop app holds. The web app has none of its own to show. */
function LicensesCard() {
  const [open, setOpen] = useState(false);
  return (
    <Card>
      <CardHeader>
        <CardTitle>Licenses</CardTitle>
        <CardDescription>
          The license of this app, and of the open source software in it.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
          Show licenses
        </Button>
        <LicensesDialog open={open} onOpenChange={setOpen} />
      </CardContent>
    </Card>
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

function LanguageCard() {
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
    <Card>
      <CardHeader>
        <CardTitle>Language</CardTitle>
        <CardDescription>
          Display language for the Bowrain interface. Untranslated text falls back to English.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <Select value={locale} onValueChange={handleChange}>
          <SelectTrigger className="w-56" aria-label="Interface language">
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
      </CardContent>
    </Card>
  );
}

/** What one workspace tells the person by email, and when. */
function WorkspaceNotifications({ workspace, many }: { workspace: Workspace; many: boolean }) {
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
        <SectionHeading>Notifications from {workspace.name}</SectionHeading>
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
        <>
          <EmailSwitches
            preferences={preferences}
            onChange={(category, email) => change.mutate({ category, channels: { email } })}
          />
          {digest ? (
            <NotificationSettings settings={digest} onChange={changeDigest} saving={savingDigest} />
          ) : (
            <div className="text-sm text-muted-foreground">Loading notification settings…</div>
          )}
        </>
      )}
    </section>
  );
}

export function UserSettingsRoute() {
  const { activeWorkspace, workspaces } = useWorkspace();
  const platform = usePlatform();
  const telemetryOptOut = platform.analytics?.optOut;

  useEffect(() => {
    document.title = "User Settings · Bowrain";
  }, []);

  return (
    <PageContainer width="standard" className="space-y-6">
      <PageHeader
        title="User Settings"
        subtitle="Profile, handle, and notification preferences for your Bowrain account."
      />

      <ProfileEmailCard />
      <ProfileHandleCard />
      <SecurityCard />
      <GitHubAccountCard />
      <LanguageCard />
      {telemetryOptOut && <TelemetryCard optOut={telemetryOptOut} />}

      {activeWorkspace && (
        <WorkspaceNotifications
          key={activeWorkspace.slug}
          workspace={activeWorkspace}
          many={workspaces.length > 1}
        />
      )}
      {platform.kind === "desktop" && <LicensesCard />}
    </PageContainer>
  );
}
