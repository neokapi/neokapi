import { useId } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Checkbox } from "@neokapi/ui-primitives";

export interface StartNowProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}

/**
 * The request for a start before the days for a withdrawal are over. The server sells
 * nothing without it: only after such a request may the price of used credits stay off a
 * refund. The person ticks it, so it starts empty.
 */
export function StartNow({ checked, onChange, disabled }: StartNowProps) {
  const id = useId();
  return (
    <div className="flex items-start gap-2.5" data-testid="start-now">
      <Checkbox
        id={id}
        className="mt-0.5 border-muted-foreground"
        checked={checked}
        disabled={disabled}
        onCheckedChange={(on) => onChange(on === true)}
      />
      <label htmlFor={id} className="text-sm">
        {t(
          "Start right away. If I withdraw within 14 days of a payment, I pay for the credits I have used.",
        )}
      </label>
    </div>
  );
}
