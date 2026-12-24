import type { ReactNode } from "react";
import { SectionHeading, SimpleTooltip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Info } from "./icons";

export interface SettingsSectionProps {
  title: ReactNode;
  icon?: ReactNode;
  count?: number;
  /** What the settings do, behind an information mark for a reader who asks. */
  help?: ReactNode;
  /** The one act the section offers, at the end of its heading. */
  action?: ReactNode;
  children: ReactNode;
  "data-testid"?: string;
}

/** One group of a settings page: its heading, its act, and what it holds. */
export function SettingsSection({
  title,
  icon,
  count,
  help,
  action,
  children,
  "data-testid": testId,
}: SettingsSectionProps) {
  return (
    <section data-testid={testId}>
      <div className="mb-2 flex min-h-8 items-center justify-between gap-4">
        <div className="flex items-center gap-1.5">
          <SectionHeading icon={icon} count={count}>
            {title}
          </SectionHeading>
          {help && (
            <SimpleTooltip content={help}>
              <button
                type="button"
                className="inline-flex cursor-help text-muted-foreground/70 hover:text-foreground"
                aria-label={t("About these settings")}
              >
                <Info className="size-3" aria-hidden />
              </button>
            </SimpleTooltip>
          )}
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}
