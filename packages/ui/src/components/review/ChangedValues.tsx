import { ArrowRight } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { ValueChange } from "@neokapi/contract-types";
import { Badge } from "../ui/badge";
import { cn } from "../../lib/utils";

/**
 * The numbers and dates that a proposed wording changes, for a person who decides
 * about it: each old value with its new one, and a mark on a value that is gone or
 * new. An empty list gives the line "Same numbers and dates", and without a list,
 * when neither wording has a value, the component is left out. It compares values
 * only, so it makes no statement about the rest of the text.
 */
export interface ChangedValuesProps {
  values?: readonly ValueChange[] | null;
  className?: string;
}

export function ChangedValues({ values, className }: ChangedValuesProps) {
  if (!values) return null;
  if (values.length === 0) {
    return (
      <p className={cn("text-xs text-muted-foreground", className)} data-slot="changed-values">
        {t("Same numbers and dates")}
      </p>
    );
  }
  return (
    <div
      className={cn("flex flex-wrap items-center gap-x-3 gap-y-1 text-xs", className)}
      data-slot="changed-values"
    >
      <span className="text-muted-foreground">{t("Changed numbers and dates")}</span>
      <ul className="contents">
        {values.map(({ was, now }, i) => (
          <li key={i} className="flex min-w-0 items-center gap-1 font-medium">
            {was && (
              <del className="break-words text-muted-foreground" translate="no">
                {was}
              </del>
            )}
            {was && now && (
              <ArrowRight
                role="img"
                aria-label={t("becomes", "a number or a date changes")}
                className="size-3 shrink-0 text-muted-foreground rtl:rotate-180"
              />
            )}
            {now && (
              <span className="break-words" translate="no">
                {now}
              </span>
            )}
            {!(was && now) && (
              <Badge variant="secondary" className="h-4 px-1.5 text-[11px]">
                {now
                  ? t("New", "a number or a date that a proposed text adds")
                  : t("Gone", "a number or a date that a proposed text leaves out")}
              </Badge>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
