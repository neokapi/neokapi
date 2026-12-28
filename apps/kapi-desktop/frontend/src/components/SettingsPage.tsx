import { useState, useEffect, useCallback } from "react";
import { Sun, Moon, Monitor, Languages, FlaskConical } from "lucide-react";
import { loadTranslations, setTranslations, t } from "@neokapi/i18n-react/runtime";
import { api, type VersionInfo } from "../hooks/useApi";
import { useError } from "./ErrorBanner";
import {
  Button,
  LicensesDialog,
  Switch,
  FieldsShape,
  PageContainer,
  PageHeader,
  SettingsRow,
} from "@neokapi/ui-primitives";
import { DevPseudoCard } from "./DevPseudoCard";
import { CredentialsPage } from "./CredentialsPage";
import { PluginManager } from "./PluginManager";
import { LocaleSettings } from "./LocaleSettings";
import { FormatsPage } from "./FormatsPage";

export type SettingsTab = "general" | "credentials" | "plugins" | "formats" | "locales";

export type ThemeMode = "system" | "light" | "dark";
export type UILanguage = "en" | "nb" | "qps" | "qpa";

const UI_LANGUAGES: { value: UILanguage; label: string; icon: typeof Languages }[] = [
  { value: "en", label: t("English", "UI Language"), icon: Languages },
  { value: "nb", label: t("Norsk (bokmål)", "UI Language"), icon: Languages },
  { value: "qps", label: t("Pseudo English (qps)", "UI Language"), icon: FlaskConical },
  { value: "qpa", label: t("Pseudo (AI)", "UI Language"), icon: FlaskConical },
];

/** Apply theme to document — resolves "system" to the OS preference. */
export function applyTheme(mode: ThemeMode) {
  if (mode === "system") {
    const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
    document.documentElement.classList.toggle("dark", prefersDark);
  } else {
    document.documentElement.classList.toggle("dark", mode === "dark");
  }
}

export interface SettingsPageProps {
  /** Pre-loaded theme for Storybook — skips api.getSettings(). */
  theme?: ThemeMode;
  /** Pre-loaded UI language for Storybook — skips api.getSettings(). */
  uiLanguage?: UILanguage;
  /** Whether the home's Get started card is hidden, as the app holds it. */
  startHereDismissed?: boolean;
  /** Bring Get started back. Absent writes the setting directly. */
  onRestoreStartHere?: () => void;
  /** The page of the app's settings on view; General when absent. */
  section?: SettingsTab;
}

/** The app's own settings, which Settings holds while "All projects" is picked. */

export function SettingsPage({
  theme: propTheme,
  uiLanguage: propLang,
  startHereDismissed: propStartHere,
  onRestoreStartHere,
  section: tab = "general",
}: SettingsPageProps = {}) {
  const [theme, setTheme] = useState<ThemeMode>(propTheme ?? "system");
  const [uiLanguage, setUILanguage] = useState<UILanguage>(propLang ?? "en");
  const [loading, setLoading] = useState(!propTheme);
  const [version, setVersion] = useState<VersionInfo | null>(null);
  // The switch shows only where a yes sends something (GetTelemetry).
  const [telemetry, setTelemetry] = useState<{ available: boolean; on: boolean } | null>(null);
  const [licensesOpen, setLicensesOpen] = useState(false);
  const [startHereRead, setStartHereRead] = useState(false);
  const startHereDismissed = propStartHere ?? startHereRead;

  const { showError } = useError();

  // Listen for OS theme changes when in "system" mode.
  useEffect(() => {
    if (theme !== "system") return;
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const handler = (e: MediaQueryListEvent) => {
      document.documentElement.classList.toggle("dark", e.matches);
    };
    mq.addEventListener("change", handler);
    return () => mq.removeEventListener("change", handler);
  }, [theme]);

  useEffect(() => {
    if (propTheme) return;
    api
      .getSettings()
      .then((settings) => {
        if (settings) {
          const t = (settings.theme || "system") as ThemeMode;
          setTheme(t);
          const l = (settings.ui_language || "en") as UILanguage;
          setUILanguage(l);
          setStartHereRead(!!settings.start_here_dismissed);
        }
      })
      .catch((err) => {
        showError("Failed to load settings", err);
      })
      .finally(() => {
        setLoading(false);
      });
  }, [showError, propTheme]);

  // Load build version info for the About card. Best-effort: outside Wails
  // (Storybook) the call returns null and the card simply doesn't render.
  useEffect(() => {
    api
      .getVersion()
      .then((v) => {
        if (v) setVersion(v);
      })
      .catch(() => {
        /* version is non-essential; ignore */
      });
  }, []);

  const handleThemeChange = useCallback(
    async (next: ThemeMode) => {
      setTheme(next);
      applyTheme(next);
      try {
        await api.setTheme(next);
      } catch (err) {
        showError("Failed to save theme", err);
      }
    },
    [showError],
  );

  useEffect(() => {
    api
      .getTelemetry()
      .then(setTelemetry)
      .catch((err) => {
        showError("Failed to load the usage data setting", err);
      });
  }, [showError]);

  const handleTelemetryChange = useCallback(
    async (on: boolean) => {
      setTelemetry({ available: true, on });
      try {
        await api.setTelemetryEnabled(on);
      } catch (err) {
        setTelemetry({ available: true, on: !on });
        showError("Failed to save the usage data setting", err);
      }
    },
    [showError],
  );

  const handleRestoreStartHere = useCallback(() => {
    if (onRestoreStartHere) {
      onRestoreStartHere();
      return;
    }
    setStartHereRead(false);
    api.restoreStartHere().catch((err) => showError("Failed to save the setting", err));
  }, [onRestoreStartHere, showError]);

  const handleLanguageChange = useCallback(
    async (next: UILanguage) => {
      setUILanguage(next);
      try {
        if (next === "en") {
          setTranslations("en", {});
        } else {
          await loadTranslations(next, `/translations/${next}.json`);
        }
        await api.setUILanguage(next);
      } catch (err) {
        showError("Failed to save language", err);
      }
    },
    [showError],
  );

  // Only the general settings wait for these values. The other sections read
  // their own.
  if (loading && tab === "general") {
    return (
      <PageContainer width="standard">
        <PageHeader title={t("App settings")} />
        <FieldsShape className="border-y border-border/60" />
      </PageContainer>
    );
  }

  return (
    <div className="flex h-full flex-col">
      {tab === "general" && (
        <div className="flex-1 overflow-auto">
          <PageContainer width="standard">
            <PageHeader title={t("App settings")} />

            {/* Labelled rows, one control each: the settings shape in
                page-patterns.md. */}
            <div className="divide-y divide-border/60 border-y border-border/60">
              <SettingsRow label={t("Appearance")}>
                <Segmented
                  label={t("Appearance")}
                  value={theme}
                  onChange={(v) => void handleThemeChange(v as ThemeMode)}
                  options={[
                    { value: "system", icon: Monitor, label: t("System") },
                    { value: "light", icon: Sun, label: t("Light") },
                    { value: "dark", icon: Moon, label: t("Dark") },
                  ]}
                />
              </SettingsRow>

              <SettingsRow label={t("Language")}>
                <Segmented
                  label={t("Language")}
                  value={uiLanguage}
                  onChange={(v) => void handleLanguageChange(v as UILanguage)}
                  options={UI_LANGUAGES}
                />
              </SettingsRow>

              <SettingsRow label={t("Get started on Home")}>
                <Button
                  size="sm"
                  variant="outline"
                  data-slot="restore-start-here"
                  disabled={!startHereDismissed}
                  onClick={handleRestoreStartHere}
                >
                  {t("Show it again")}
                </Button>
              </SettingsRow>

              {telemetry?.available && (
                <SettingsRow
                  label={t("Usage data")}
                  help={t(
                    "Which commands, options, formats and screens you use, and where you click on three of the screens. Never your texts, file names or project names. This counts for the kapi command line too.",
                  )}
                >
                  <Switch
                    aria-label={t("Send usage data")}
                    checked={telemetry.on}
                    onCheckedChange={(checked) => void handleTelemetryChange(checked)}
                  />
                </SettingsRow>
              )}

              {version && (
                <SettingsRow label={t("Version")}>
                  <span
                    translate="no"
                    className="font-mono text-xs text-muted-foreground"
                    data-testid="version-info"
                  >
                    {version.version || "dev"} · {version.commit || "unknown"} ·{" "}
                    {version.build_date || "unknown"}
                  </span>
                </SettingsRow>
              )}

              <SettingsRow label={t("Licenses")}>
                <Button size="sm" variant="outline" onClick={() => setLicensesOpen(true)}>
                  {t("Show licenses")}
                </Button>
                <LicensesDialog open={licensesOpen} onOpenChange={setLicensesOpen} />
              </SettingsRow>
            </div>

            <div className="mt-6">
              <DevPseudoCard />
            </div>
          </PageContainer>
        </div>
      )}

      {tab === "credentials" && (
        <div className="flex-1 overflow-auto">
          <CredentialsPage />
        </div>
      )}

      {tab === "plugins" && (
        <div className="flex-1 overflow-auto">
          <PluginManager />
        </div>
      )}

      {tab === "formats" && (
        <div className="flex-1 overflow-auto">
          <FormatsPage />
        </div>
      )}

      {tab === "locales" && (
        <div className="flex-1 overflow-auto">
          <LocaleSettings />
        </div>
      )}
    </div>
  );
}

/** A small segmented control: one choice among a few, each with an icon. */
function Segmented({
  label,
  value,
  onChange,
  options,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: { value: string; label: string; icon: React.ComponentType<{ size?: number }> }[];
}) {
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className="flex rounded-md border border-border p-0.5"
    >
      {options.map(({ value: v, label: l, icon: Icon }) => (
        <button
          key={v}
          type="button"
          role="radio"
          // Each label arrives translated, so the button is not extracted.
          translate="no"
          aria-checked={value === v}
          onClick={() => onChange(v)}
          className={`flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none ${
            value === v
              ? "bg-accent font-medium text-foreground"
              : "text-muted-foreground hover:text-foreground"
          }`}
        >
          <Icon size={13} />
          {l}
        </button>
      ))}
    </div>
  );
}
