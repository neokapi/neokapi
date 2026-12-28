import { useId } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { countries, VAT_RATES } from "../vat";

/** Who buys, and for a private person in which country ("" is any other). */
export type Buyer = { kind: "company" } | { kind: "person"; country: string };

// The pseudo-locales are English text with marks added.
const COUNTRIES = countries(["qps", "qpa"].includes(__LOCALE__) ? "en" : __LOCALE__);

/** The VAT that a private person pays, or undefined for any other buyer. */
export function vatOf(buyer: Buyer): { percent: number; country: string } | undefined {
  if (buyer.kind !== "person" || !buyer.country) return undefined;
  const country = COUNTRIES.find(({ code }) => code === buyer.country)?.name ?? buyer.country;
  return { percent: VAT_RATES[buyer.country], country };
}

const CHOICE =
  "cursor-pointer whitespace-nowrap rounded-md px-3 py-1.5 font-medium text-muted-foreground transition hover:text-foreground has-checked:bg-primary has-checked:text-primary-foreground has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-ring";

/** Chooses whose prices the page shows. Nothing of it is stored or sent. */
export function BuyerSwitch({
  buyer,
  country,
  onChange,
}: {
  buyer: Buyer;
  /** The country that a private person starts with. */
  country: string;
  onChange: (buyer: Buyer) => void;
}) {
  const name = useId();

  return (
    <div className="flex flex-wrap items-center gap-x-8 gap-y-3 text-sm">
      <div
        role="radiogroup"
        aria-labelledby={`${name}-label`}
        className="flex flex-wrap items-center gap-x-3 gap-y-2"
      >
        <span id={`${name}-label`} className="text-muted-foreground">
          Prices for
        </span>
        <div className="flex rounded-lg border border-border bg-card p-1">
          <label className={CHOICE}>
            <input
              type="radio"
              name={name}
              className="sr-only"
              checked={buyer.kind === "company"}
              onChange={() => onChange({ kind: "company" })}
            />
            Companies
          </label>
          <label className={CHOICE}>
            <input
              type="radio"
              name={name}
              className="sr-only"
              checked={buyer.kind === "person"}
              onChange={() => onChange({ kind: "person", country })}
            />
            Private persons
          </label>
        </div>
      </div>
      {buyer.kind === "person" && (
        <label className="flex items-center gap-3 text-muted-foreground">
          Country
          <select
            value={buyer.country}
            onChange={(event) => onChange({ kind: "person", country: event.target.value })}
            className="h-10 rounded-lg border border-border bg-card px-3 text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            {COUNTRIES.map((c) => (
              <option key={c.code} value={c.code}>
                {c.name}
              </option>
            ))}
            <option value="">{t("Another country")}</option>
          </select>
        </label>
      )}
    </div>
  );
}
