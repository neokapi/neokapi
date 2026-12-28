import { useState } from "react";
import { Check, Users, Building2, type LucideIcon } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { CONTACT_EMAIL, SIGNUP_URL } from "../links";
import { useReveal } from "../useReveal";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_PLANS } from "../sections";
import { browserZone, formatDollars, guessCountry, withVat } from "../vat";
import { BuyerSwitch, vatOf, type Buyer } from "./BuyerSwitch";
import plansCatalog from "../generated/plans.json";

// Plan IDs, prices, credit allowances, limits and billing flags come from
// plans.json, generated from bowrain/billing/plans.go and checked by
// plans_gen_test.go. Change those values in Go and regenerate the JSON.
//
// Descriptions, icons and CTA labels are authored here and joined to generated
// fields by plan ID.

type PlanId = "team" | "enterprise";

type PlanFacts = (typeof plansCatalog.plans)[number];

/** Compact human credits: 200000 → "200K", 3_000_000 → "3M". */
function formatCredits(n: number): string {
  if (n >= 1_000_000) return `${n / 1_000_000}M`;
  if (n >= 1_000) return `${n / 1_000}K`;
  return String(n);
}

/** A price for the buyer: with the VAT of their country for a private person. */
function priceFor(buyer: Buyer, cents: number): string {
  return formatDollars(withVat(cents / 100, buyer.kind === "person" ? buyer.country : ""));
}

type Marketing = {
  icon: LucideIcon;
  name: string;
  description: string;
  /** Absent for a plan with the price of the catalog. */
  price?: string;
  priceNote: string;
  cta: string;
  ctaHref: string;
  featured?: boolean;
  /** Feature bullets: hand-authored phrasing, generated numbers woven in. */
  features: (f: PlanFacts) => string[];
};

const MARKETING: Record<PlanId, Marketing> = {
  team: {
    icon: Users,
    name: t("Team"),
    description: t("For one person or a whole team, with connectors and automation."),
    priceNote: t("a month for each editor"),
    cta: t("Start your trial"),
    // A new account is in the trial at once, so the link has no plan to pay for.
    ctaHref: SIGNUP_URL,
    featured: true,
    features: (f) => [
      t("{credits} AI credits a month for each editor, shared by the workspace", {
        credits: formatCredits(f.monthlyCredits),
      }),
      t("Up to {markets} markets across {brands} brands", {
        markets: f.maxMarkets,
        brands: f.maxBrands,
      }),
      t("Editors may change the voice or the terms. All other members are free"),
      t("Unlimited projects and checks"),
      t("All formats and workflow tools"),
      t("Content memory and terms"),
      t("Translate and review together"),
      t("Git and custom connectors"),
      t("REST API access"),
      t("Bring your own AI key: uses no credits"),
      t("Priority support"),
    ],
  },
  enterprise: {
    icon: Building2,
    name: t("Enterprise"),
    description: t("For organizations with SSO, compliance, and deployment requirements."),
    price: t("Custom"),
    priceNote: "",
    cta: t("Talk to us"),
    ctaHref: `mailto:${CONTACT_EMAIL}`,
    features: () => [
      t("Everything in Team, plus:"),
      t("Unlimited markets, brands and editors"),
      t("Unlimited AI credits"),
      t("SSO / SAML"),
      t("Audit trails"),
      t("On-premise deployment option"),
      t("Dedicated support & SLA"),
    ],
  },
};

type Tier = {
  id: PlanId;
  name: string;
  icon: LucideIcon;
  description: string;
  price: string | ((buyer: Buyer) => string);
  priceNote: string;
  cta: string;
  ctaHref: string;
  featured?: boolean;
  features: string[];
};

const isPlanId = (id: string): id is PlanId => id in MARKETING;

// Tier order follows the generated catalog (team → enterprise). An entry of the
// catalog without a text here is not for sale.
const TIERS: Tier[] = plansCatalog.plans.flatMap((facts): Tier[] => {
  const { id } = facts;
  if (!isPlanId(id)) return [];
  const m = MARKETING[id];
  return [
    {
      id,
      name: m.name,
      icon: m.icon,
      description: m.description,
      price: priceOf(facts, m),
      priceNote: m.priceNote,
      cta: m.cta,
      ctaHref: m.ctaHref,
      featured: m.featured,
      features: m.features(facts),
    },
  ];
});

/** The price of a tier. It depends on the buyer when VAT comes on top of it. */
function priceOf(facts: PlanFacts, m: Marketing): Tier["price"] {
  const { priceCents } = facts;
  if (m.price !== undefined || priceCents === null) return m.price ?? "";
  return (buyer) => priceFor(buyer, priceCents);
}

/** What the price of a paid plan includes for this buyer. */
function vatNote(buyer: Buyer): string {
  const vat = vatOf(buyer);
  if (vat) return t("with {percent}% VAT ({country})", vat);
  if (buyer.kind === "person") return t("plus the tax of your country");
  return t("plus VAT where it applies");
}

export function Plans() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_PLANS);
  const ref = useReveal();
  const [country] = useState(() => guessCountry(browserZone(), navigator.languages));
  const [buyer, setBuyer] = useState<Buyer>({ kind: "company" });
  const { trialDays } = plansCatalog;
  const trialCredits = formatCredits(plansCatalog.trialGrantCredits);
  const packCredits = formatCredits(plansCatalog.creditPack.credits);
  const packPrice = priceFor(buyer, plansCatalog.creditPack.priceCents);

  return (
    <section id="pricing" ref={sectionRef} className="border-t border-border/60 bg-secondary/40">
      <div ref={ref} className="reveal mx-auto max-w-6xl px-6 py-24">
        <div className="max-w-3xl">
          <h2 className="font-display text-4xl font-semibold tracking-tight">Plans</h2>
          <p className="mt-4 text-lg font-medium">Try Team for {trialDays} days, without a card.</p>
          {!plansCatalog.paymentOpen && (
            <p className="mt-1 text-muted-foreground">
              Payment is not open yet, and your trial does not end before it is.
            </p>
          )}
        </div>

        <dl className="mt-8 grid max-w-4xl gap-6 text-sm leading-relaxed md:grid-cols-3 md:gap-8">
          <div>
            <dt className="font-medium">The trial</dt>
            <dd className="mt-1 text-muted-foreground">
              Your first workspace starts with {trialDays} days of Team and {trialCredits} AI
              credits.
            </dd>
          </div>
          <div>
            <dt className="font-medium">After the trial</dt>
            <dd className="mt-1 text-muted-foreground">
              The workspace is read-only until the owner subscribes. You can still read, search,
              download and export everything. Nothing is deleted.
            </dd>
          </div>
          <div>
            <dt className="font-medium">AI credits</dt>
            <dd className="mt-1 text-muted-foreground">
              Team adds credits each month. If you need more, {packCredits} credits cost {packPrice}{" "}
              and never expire. With your own AI key, you use no credits.
            </dd>
          </div>
        </dl>

        <div className="mt-8">
          <BuyerSwitch buyer={buyer} country={country} onChange={setBuyer} />
        </div>

        <div className="mt-10 grid max-w-4xl gap-6 md:grid-cols-2">
          {TIERS.map((tier) => {
            const Icon = tier.icon;
            const hasNote = tier.priceNote !== "";

            return (
              <div
                key={tier.id}
                className={`relative flex flex-col rounded-xl border p-6 ${
                  tier.featured
                    ? "border-primary/50 bg-card shadow-lg shadow-primary/5"
                    : "border-border bg-card"
                }`}
              >
                <div className="mb-4 flex items-center gap-3">
                  <div
                    className={`flex h-10 w-10 items-center justify-center rounded-lg ${
                      tier.featured ? "bg-primary/15" : "bg-secondary"
                    }`}
                  >
                    <Icon
                      className={`h-5 w-5 ${tier.featured ? "text-primary" : "text-muted-foreground"}`}
                    />
                  </div>
                  <h3 className="text-xl font-semibold">{tier.name}</h3>
                </div>

                <p className="text-sm text-muted-foreground">{tier.description}</p>

                <div className="mt-6 mb-6">
                  <div className="text-3xl font-bold">
                    {typeof tier.price === "string" ? tier.price : tier.price(buyer)}
                  </div>
                  {hasNote && (
                    <div className="mt-1 text-sm text-muted-foreground">{tier.priceNote}</div>
                  )}
                  {typeof tier.price !== "string" && (
                    <div className="mt-1 text-sm text-muted-foreground">{vatNote(buyer)}</div>
                  )}
                </div>

                <a
                  href={tier.ctaHref}
                  className={`mb-8 flex items-center justify-center rounded-xl px-6 py-3 text-sm font-medium transition ${
                    tier.featured
                      ? "bg-primary text-primary-foreground hover:opacity-90"
                      : "border border-border bg-card hover:border-muted-foreground"
                  }`}
                >
                  {tier.cta}
                </a>

                <ul className="flex-1 space-y-3">
                  {tier.features.map((feature, i) => {
                    const isHeader = feature.endsWith(":");
                    return (
                      <li
                        key={i}
                        className={`flex items-start gap-2 text-sm ${
                          isHeader ? "font-medium" : "text-muted-foreground"
                        }`}
                      >
                        {!isHeader && (
                          <Check
                            className={`mt-0.5 h-4 w-4 shrink-0 ${
                              tier.featured ? "text-primary" : "text-muted-foreground/60"
                            }`}
                          />
                        )}
                        {feature}
                      </li>
                    );
                  })}
                </ul>
              </div>
            );
          })}
        </div>

        <p className="mt-8 max-w-4xl text-sm text-muted-foreground/80">
          The open-source{" "}
          <code className="rounded bg-secondary px-1.5 py-0.5 text-xs text-secondary-foreground">
            kapi
          </code>{" "}
          toolchain is free: formats, workflow tools, and AI translation, on your own machine. No
          account required.
        </p>
      </div>
    </section>
  );
}
