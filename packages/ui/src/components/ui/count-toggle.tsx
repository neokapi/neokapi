import { t } from "@neokapi/i18n-react/runtime";
import * as React from "react";
import { Toggle } from "./toggle";

export interface CountToggleProps extends Omit<
  React.ComponentProps<typeof Toggle>,
  "size" | "variant" | "onPressedChange" | "onClick"
> {
  /** How many things the filter leaves. */
  count?: number | undefined;
  onPress: () => void;
}

/** One filter of a row of them, with how many things it leaves. */
export function CountToggle({
  count,
  onPress,
  children,
  ...props
}: CountToggleProps): React.ReactElement {
  return (
    <Toggle size="sm" variant="outline" onPressedChange={onPress} {...props}>
      {children}
      {count !== undefined && (
        <span className="tabular-nums text-muted-foreground">
          {t("{count, number}", "a count beside a filter", { count })}
        </span>
      )}
    </Toggle>
  );
}
