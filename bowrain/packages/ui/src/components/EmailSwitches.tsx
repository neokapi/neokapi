import { Switch } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { NotificationPreference } from "../types/api";
import { SettingLine } from "./SettingLine";

interface EmailSwitchesProps {
  /** Every preference of the person in the workspace. */
  preferences: NotificationPreference[];
  /** Called with the kind of email the person turned on or off. */
  onChange: (category: string, email: boolean) => void;
}

/** What a kind of email is called, and when it is sent. */
function describe(category: string): { label: string; when: string } {
  switch (category) {
    case "task":
      return {
        label: t("Changes to approve, and tasks"),
        when: t(
          "A change waits for your approval, you get an urgent task, or your task is almost due. Changes wait in Review either way.",
        ),
      };
    case "quality":
      return {
        label: t("Quality gates"),
        when: t("Content does not pass a quality gate."),
      };
    case "automation":
      return {
        label: t("Work that stopped"),
        when: t("Work you are responsible for did not finish."),
      };
    default:
      return { label: category, when: "" };
  }
}

/**
 * One line with a switch for each kind of email this server sends at once, in
 * one workspace. The server sends the list of those kinds.
 */
export function EmailSwitches({ preferences, onChange }: EmailSwitchesProps) {
  return preferences
    .filter((p) => p.sends_email)
    .map((p) => {
      const { label, when } = describe(p.category);
      const id = `email-${p.category}`;
      return (
        <SettingLine
          key={p.category}
          label={label}
          help={when}
          htmlFor={id}
          action={
            <Switch
              id={id}
              checked={p.channels.email}
              onCheckedChange={(on: boolean) => onChange(p.category, on)}
            />
          }
        />
      );
    });
}
