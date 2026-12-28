import { useEffect, useState } from "react";
import { Minus, Plus } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, Input } from "@neokapi/ui-primitives";

export interface SeatsFieldProps {
  id?: string;
  value: number;
  /** The seats the workspace needs at least. */
  min?: number;
  /** The seats the plan includes at most. Absent for a plan without a limit. */
  max?: number;
  onChange: (seats: number) => void;
  disabled?: boolean;
  describedBy?: string;
}

/** The number of seats, with a button for one less and one more. */
export function SeatsField({
  id,
  value,
  min = 1,
  max = Infinity,
  onChange,
  disabled,
  describedBy,
}: SeatsFieldProps) {
  // The text of the field, which is empty while the person types a new number.
  const [text, setText] = useState(String(value));
  useEffect(() => setText(String(value)), [value]);

  const inRange = (seats: number) => Math.min(Math.max(seats, min), max);

  return (
    <div className="flex items-center gap-1.5">
      <Button
        type="button"
        variant="outline"
        size="icon"
        aria-label={t("One seat less")}
        disabled={disabled || value <= min}
        onClick={() => onChange(inRange(value - 1))}
      >
        <Minus aria-hidden />
      </Button>
      <Input
        id={id}
        type="number"
        inputMode="numeric"
        min={min}
        max={max === Infinity ? undefined : max}
        step={1}
        value={text}
        disabled={disabled}
        aria-describedby={describedBy}
        className="w-16 text-center tabular-nums [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none"
        onChange={(e) => {
          setText(e.target.value);
          const seats = Number.parseInt(e.target.value, 10);
          if (Number.isFinite(seats) && seats === inRange(seats)) onChange(seats);
        }}
        onBlur={() => {
          const seats = Number.parseInt(text, 10);
          const next = Number.isFinite(seats) && seats !== value ? inRange(seats) : value;
          setText(String(next));
          if (next !== value) onChange(next);
        }}
      />
      <Button
        type="button"
        variant="outline"
        size="icon"
        aria-label={t("One seat more")}
        disabled={disabled || value >= max}
        onClick={() => onChange(inRange(value + 1))}
      >
        <Plus aria-hidden />
      </Button>
    </div>
  );
}
