import type { ReactNode } from "react";
import { SettingsRow } from "@neokapi/ui-primitives";

interface SettingLineProps {
  /** The setting's name. */
  label: ReactNode;
  /** What the setting does, behind the information mark beside the label. */
  help?: ReactNode;
  /** The id of the control in `action`, so the label focuses it. */
  htmlFor?: string;
  /** What the setting is now. */
  value?: ReactNode;
  /** The control at the end of the line: a button, a switch or a list. */
  action?: ReactNode;
  /** What opens under the line, such as the form that changes the value. */
  children?: ReactNode;
}

/**
 * One line of a settings list: the name of a setting, what it is now, and the
 * control that changes it. Lines sit together in one card with
 * `divide-y divide-border/50`, so a page has one card for each subject and none
 * for each setting. What a change leads to belongs in the form that opens
 * under the line, where the person decides.
 */
export function SettingLine({ label, help, htmlFor, value, action, children }: SettingLineProps) {
  return (
    <SettingsRow label={label} help={help} htmlFor={htmlFor}>
      <div className="flex min-h-9 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="min-w-0 text-sm">{value}</div>
        {action}
      </div>
      <div className="space-y-3 pt-3 empty:hidden">{children}</div>
    </SettingsRow>
  );
}
