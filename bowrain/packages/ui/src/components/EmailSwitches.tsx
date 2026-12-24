import { Card, CardContent, CardHeader, CardTitle, Switch } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { NotificationPreference } from "../types/api";
import { Mail } from "./icons";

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
 * One switch for each kind of email this server sends at once, in one
 * workspace. The server says which kinds it sends.
 */
export function EmailSwitches({ preferences, onChange }: EmailSwitchesProps) {
  const kinds = preferences.filter((p) => p.sends_email);
  if (kinds.length === 0) return null;

  return (
    <Card data-testid="email-switches">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Mail className="h-4 w-4" />
          Emails sent at once
        </CardTitle>
      </CardHeader>
      <CardContent>
        <ul className="divide-y divide-border/50">
          {kinds.map((p) => {
            const { label, when } = describe(p.category);
            const id = `email-${p.category}`;
            return (
              <li key={p.category} className="flex items-start justify-between gap-8 py-3">
                <div className="min-w-0">
                  <label htmlFor={id} className="text-sm font-medium">
                    {label}
                  </label>
                  {when && (
                    <p
                      id={`${id}-when`}
                      className="mt-0.5 max-w-prose text-sm text-muted-foreground"
                    >
                      {when}
                    </p>
                  )}
                </div>
                <Switch
                  id={id}
                  checked={p.channels.email}
                  onCheckedChange={(on: boolean) => onChange(p.category, on)}
                  aria-describedby={when ? `${id}-when` : undefined}
                />
              </li>
            );
          })}
        </ul>
      </CardContent>
    </Card>
  );
}
