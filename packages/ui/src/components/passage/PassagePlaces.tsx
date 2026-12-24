import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { ChevronLeft, ChevronRight } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { PassageAt, type PassageAtProps } from "./PassageAt";

export interface PassagePlacesProps extends Omit<PassageAtProps, "at"> {
  /** What the places have in common, as a heading: "What becomes a finding". */
  label: string;
  /** The places, each as whoever recorded it gives its address. At least one. */
  places: readonly PassageAddress[];
  /** How many there are in all, where `places` holds only the first of them. */
  total?: number;
}

/**
 * The places one thing is about, read one at a time: `PassageAt` under a
 * heading, with the way to the next place. It starts at the first, and again
 * when it is given other places.
 */
export function PassagePlaces({
  label,
  places,
  total,
  className,
  ...view
}: PassagePlacesProps): React.ReactElement {
  // The list is often built afresh on each render, so the reader's position
  // belongs to what the list says and not to the object.
  const list = JSON.stringify(places);
  const [position, setPosition] = React.useState({ list, index: 0 });
  const index = position.list === list ? position.index : 0;
  const id = React.useId();
  const count = places.length;
  const step = (by: number) => {
    const to = index + by;
    if (to >= 0 && to < count) setPosition({ list, index: to });
  };
  return (
    <section
      aria-labelledby={id}
      data-passage-places={count}
      className={cn("flex min-w-0 flex-col gap-2", className)}
    >
      <div className="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1">
        <h3 id={id} className="text-sm font-medium">
          {label}
        </h3>
        {count > 1 && (
          <div className="ml-auto flex items-center gap-1">
            <span
              role="status"
              className="text-[11px] text-muted-foreground tabular-nums"
              data-passage-position={index + 1}
            >
              {total !== undefined && total > count
                ? t(
                    "{number} of the first {count}, {total, number} in all",
                    "the place on screen",
                    {
                      number: index + 1,
                      count,
                      total,
                    },
                  )
                : t("{number} of {count}", "the place on screen", { number: index + 1, count })}
            </span>
            {/* A button at its end stays focusable, so the keyboard keeps its place. */}
            <Button
              variant="outline"
              size="icon-xs"
              className="aria-disabled:opacity-50"
              aria-label={t("Previous place")}
              aria-disabled={index === 0}
              onClick={() => step(-1)}
            >
              <ChevronLeft aria-hidden />
            </Button>
            <Button
              variant="outline"
              size="icon-xs"
              className="aria-disabled:opacity-50"
              aria-label={t("Next place")}
              aria-disabled={index === count - 1}
              onClick={() => step(1)}
            >
              <ChevronRight aria-hidden />
            </Button>
          </div>
        )}
      </div>
      {places[index] && <PassageAt {...view} at={places[index]} />}
    </section>
  );
}
