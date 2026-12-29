import { useEffect, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  useWorkspace,
  useApi,
  useAnalytics,
  AnalyticsEvents,
  Button,
  ChangeButton,
  Card,
  CardContent,
  ErrorNotice,
  Input,
  SettingsRow,
  SettingsSection,
  Textarea,
  WorkspaceLanguageSettings,
  type WebVersionInfo,
} from "@neokapi/ui";
import { Info } from "lucide-react";
import { archivedProjectsQueryOptions, configQueryOptions } from "../../queries";
import { DeleteWorkspace } from "./DeleteWorkspace";
import { SettingsLink, SettingsPage } from "./settings-page";

function SettingsField({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="grid grid-cols-3 gap-2 items-baseline py-2.5 border-b border-border/50 last:border-b-0">
      <div className="text-xs font-semibold text-muted-foreground uppercase tracking-wider">
        {label}
      </div>
      <div className={`col-span-2 text-sm text-foreground ${mono ? "font-mono text-xs" : ""}`}>
        {value}
      </div>
    </div>
  );
}

/**
 * The workspace's name and description. When `editable` (admin/owner), Name and Description can
 * be renamed via updateWorkspace. The slug and the role are shown as they are.
 */
function IdentityCard({ editable }: { editable: boolean }) {
  const { activeWorkspace, setActiveWorkspace } = useWorkspace();
  const adapter = useApi();
  const { capture } = useAnalytics();

  const [name, setName] = useState(activeWorkspace?.name ?? "");
  const [description, setDescription] = useState(activeWorkspace?.description ?? "");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);

  // Re-seed the form when the active workspace changes (e.g. switching orgs).
  useEffect(() => {
    setName(activeWorkspace?.name ?? "");
    setDescription(activeWorkspace?.description ?? "");
    setError(null);
  }, [activeWorkspace?.slug, activeWorkspace?.name, activeWorkspace?.description]);

  if (!activeWorkspace) return null;

  const trimmedName = name.trim();
  const trimmedDescription = description.trim();
  const dirty =
    trimmedName !== activeWorkspace.name ||
    trimmedDescription !== (activeWorkspace.description ?? "");
  const canSave = editable && dirty && trimmedName.length > 0 && !saving;

  const handleSave = async () => {
    if (!canSave) return;
    setSaving(true);
    setError(null);
    try {
      const updated = await adapter.updateWorkspace(activeWorkspace.slug, {
        name: trimmedName,
        description: trimmedDescription,
      });
      capture(AnalyticsEvents.settingsSaved, { section: "general" });
      setActiveWorkspace(updated);
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  };

  const handleReset = () => {
    setName(activeWorkspace.name);
    setDescription(activeWorkspace.description ?? "");
    setError(null);
  };

  if (!editable) {
    return (
      <Card>
        <CardContent>
          <div className="grid">
            <SettingsField label="Name" value={activeWorkspace.name} />
            <SettingsField label="Slug" value={activeWorkspace.slug} mono />
            <SettingsField
              label="Description"
              value={activeWorkspace.description || "No description"}
            />
            <SettingsField label="Your role" value={activeWorkspace.role} />
          </div>
        </CardContent>
      </Card>
    );
  }

  return (
    <Card>
      <CardContent className="space-y-4">
        <SettingsRow label="Name" htmlFor="ws-name">
          <Input
            id="ws-name"
            value={name}
            maxLength={120}
            onChange={(e) => setName(e.target.value)}
            placeholder="Workspace name"
          />
        </SettingsRow>
        <SettingsRow label="Description" htmlFor="ws-description">
          <Textarea
            id="ws-description"
            value={description}
            rows={3}
            maxLength={500}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="What this workspace is for (optional)"
          />
        </SettingsRow>
        <div className="grid">
          <SettingsField label="Slug" value={activeWorkspace.slug} mono />
          <SettingsField label="Your role" value={activeWorkspace.role} />
        </div>
        {error != null && <ErrorNotice error={error} />}
        <div className="flex items-center justify-end gap-2">
          {dirty && (
            <Button variant="ghost" onClick={handleReset} disabled={saving}>
              Reset
            </Button>
          )}
          <ChangeButton onClick={handleSave} disabled={!canSave}>
            {saving ? "Saving…" : "Save changes"}
          </ChangeButton>
        </div>
      </CardContent>
    </Card>
  );
}

/** The build of the server and of the web app, to quote in a report. */
function Versions() {
  const api = useApi();
  const { data: server } = useQuery(configQueryOptions(api));
  const { data: web } = useQuery({
    queryKey: ["web-version"],
    queryFn: async (): Promise<WebVersionInfo | null> => {
      const r = await fetch("/version.json");
      return r.ok ? r.json() : null;
    },
    staleTime: Infinity,
    retry: false,
  });
  const built = (v: { version: string; commit: string; build_date: string }) =>
    // A version without a tag is the commit.
    [...new Set([v.version, v.commit, v.build_date])].filter(Boolean).join(" · ");
  if (!server && !web) return null;
  return (
    <SettingsSection title={t("Versions")} icon={<Info size={14} />}>
      <Card className="px-4 py-1">
        <div className="grid">
          {server && <SettingsField label={t("Server")} value={built(server)} mono />}
          {web && <SettingsField label={t("Web app")} value={built(web)} mono />}
        </div>
      </Card>
    </SettingsSection>
  );
}

/** What the workspace is, the languages its projects share, and its archive. */
export function WorkspaceGeneralRoute() {
  const { activeWorkspace } = useWorkspace();
  const api = useApi();
  const navigate = useNavigate();
  const { data: archived } = useQuery({
    ...archivedProjectsQueryOptions(api, activeWorkspace?.slug ?? ""),
    enabled: !!activeWorkspace,
  });
  if (!activeWorkspace) return null;
  const isAdmin = activeWorkspace.role === "owner" || activeWorkspace.role === "admin";

  return (
    <SettingsPage page={t("General")}>
      <IdentityCard editable={isAdmin} />
      <WorkspaceLanguageSettings workspace={activeWorkspace} />
      <Card className="px-4 py-1">
        <SettingsLink
          label={t("Archived projects")}
          action={t(
            "{count, plural, =0 {See the archive} one {See # project} other {See # projects}}",
            {
              count: archived?.length ?? 0,
            },
          )}
          onOpen={() =>
            void navigate({
              to: "/$workspace/settings/archived",
              params: { workspace: activeWorkspace.slug },
            })
          }
        />
      </Card>
      <Versions />
      {activeWorkspace.role === "owner" && <DeleteWorkspace workspace={activeWorkspace} />}
    </SettingsPage>
  );
}
