import { t } from "@neokapi/i18n-react/runtime";
import {
  Input,
  Label,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
} from "@neokapi/ui-primitives";
import * as React from "react";
import { SettingLine } from "./SettingLine";

/** Digest settings as returned from the API. */
export interface DigestSettings {
  frequency: "daily" | "weekly" | "off";
  quiet_start?: string; // HH:MM, e.g. "22:00"; without one there are no quiet hours
  quiet_end?: string; // HH:MM, e.g. "08:00"
  timezone: string; // IANA, e.g. "America/New_York"
}

interface NotificationSettingsProps {
  /** Current digest settings. */
  settings: DigestSettings;
  /** Called when user changes any setting. */
  onChange: (settings: DigestSettings) => void;
  /** Whether a save is in progress. */
  saving?: boolean;
}

/** Common IANA timezones for the dropdown. */
const timezones = [
  "UTC",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "America/Sao_Paulo",
  "Europe/London",
  "Europe/Paris",
  "Europe/Berlin",
  "Europe/Moscow",
  "Asia/Dubai",
  "Asia/Kolkata",
  "Asia/Shanghai",
  "Asia/Tokyo",
  "Asia/Seoul",
  "Australia/Sydney",
  "Pacific/Auckland",
];

/**
 * The lines for the digest: how often it is sent, its quiet hours and the time
 * zone of both. Without a digest the last two have no effect, so they are not
 * shown.
 *
 * This is a controlled component: it calls `onChange` with the full updated
 * settings object whenever the user modifies a value. The parent is responsible
 * for persisting via the API.
 */
export function NotificationSettings({ settings, onChange, saving }: NotificationSettingsProps) {
  const quietEnabled = Boolean(settings.quiet_start && settings.quiet_end);

  function update(patch: Partial<DigestSettings>) {
    onChange({ ...settings, ...patch });
  }

  function toggleQuietHours(enabled: boolean) {
    if (enabled) {
      update({ quiet_start: "22:00", quiet_end: "08:00" });
    } else {
      update({ quiet_start: "", quiet_end: "" });
    }
  }

  return (
    <>
      <SettingLine
        label="Email digest"
        help={t("A summary of what you have not read.")}
        htmlFor="digest-frequency"
        value={saving && <span className="text-muted-foreground">Saving...</span>}
        action={
          <Select
            value={settings.frequency}
            onValueChange={(v: string) => update({ frequency: v as DigestSettings["frequency"] })}
          >
            <SelectTrigger id="digest-frequency" className="w-56">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="daily">Daily</SelectItem>
              <SelectItem value="weekly">Weekly</SelectItem>
              <SelectItem value="off">Off</SelectItem>
            </SelectContent>
          </Select>
        }
      />
      {settings.frequency !== "off" && (
        <>
          <SettingLine
            label="Quiet hours"
            help={t(
              "The digest is not sent during these hours. The emails sent at once always are.",
            )}
            htmlFor="quiet-toggle"
            value={
              quietEnabled && (
                <div className="flex flex-wrap items-center gap-2">
                  <Label htmlFor="quiet-start" className="font-normal">
                    From
                  </Label>
                  <Input
                    id="quiet-start"
                    type="time"
                    value={settings.quiet_start}
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      update({ quiet_start: e.target.value })
                    }
                    className="w-32 dark:[color-scheme:dark]"
                  />
                  <Label htmlFor="quiet-end" className="font-normal">
                    Until
                  </Label>
                  <Input
                    id="quiet-end"
                    type="time"
                    value={settings.quiet_end}
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                      update({ quiet_end: e.target.value })
                    }
                    className="w-32 dark:[color-scheme:dark]"
                  />
                </div>
              )
            }
            action={
              <Switch id="quiet-toggle" checked={quietEnabled} onCheckedChange={toggleQuietHours} />
            }
          />
          <SettingLine
            label="Timezone"
            htmlFor="timezone"
            action={
              <Select
                value={settings.timezone}
                onValueChange={(v: string) => update({ timezone: v })}
              >
                <SelectTrigger id="timezone" className="w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {timezones.map((tz) => (
                    <SelectItem key={tz} value={tz}>
                      {tz.replace(/_/g, " ")}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            }
          />
        </>
      )}
    </>
  );
}
