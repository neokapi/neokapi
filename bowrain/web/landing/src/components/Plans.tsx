import { Check, Gift, Users, Building2, type LucideIcon } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { CONTACT_EMAIL, SIGNUP_URL, signupUrl } from "../links";
import { useReveal } from "../useReveal";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_PLANS } from "../sections";
import plansCatalog from "../generated/plans.json";

// Plan IDs, credit allowances, limits and billing flags come from plans.json,
// generated from bowrain/billing/plans.go and checked by plans_gen_test.go.
// Change those values in Go and regenerate the JSON.
//
// Descriptions, icons, CTA labels and dollar prices are authored here and joined
// to generated fields by plan ID. Dollar prices are configured in Stripe
// (DECISIONS L4).

type PlanId = "free" | "team" | "enterprise";

type PlanFacts = (typeof plansCatalog.plans)[number];

/** Compact human credits: 200000 → "200K", 3_000_000 → "3M". */
function formatCredits(n: number): string {
  if (n >= 1_000_000) return `${n / 1_000_000}M`;
  if (n >= 1_000) return `${n / 1_000}K`;
  return String(n);
}

type Marketing = {
  icon: LucideIcon;
  name: string;
  description: string;
  price: string;
  priceNote: string;
  cta: string;
  featured?: boolean;
  /** Feature bullets: hand-authored phrasing, generated numbers woven in. */
  features: (f: PlanFacts) => string[];
};

const MARKETING: Record<PlanId, Marketing> = {
  free: {
    icon: Gift,
    name: t("Free"),
    description: t("For an individual evaluating the platform or running a single project."),
    price: "$0",
    priceNote: t("forever"),
    cta: t("Get started"),
    features: (f) => [
      t("{credits} one-time AI trial credits", {
        credits: formatCredits(plansCatalog.trialGrantCredits),
      }),
      t("{markets} markets, {brands} brand", { markets: f.maxMarkets, brands: f.maxBrands }),
      t("One editor, the owner. All other members are free"),
      t("Unlimited checks"),
      t("All formats and workflow tools"),
      t("Content memory & terminology"),
      t("Shared editor with review"),
      t("Bring your own AI key: uses no credits"),
      t("REST API access"),
      t("Community support"),
    ],
  },
  team: {
    icon: Users,
    name: t("Team"),
    description: t(
      "For teams in which several people set the voice and the terms, with connectors and automation.",
    ),
    price: "$20",
    priceNote: t("a month for each editor, plus VAT where it applies"),
    cta: t("Start free trial"),
    featured: true,
    features: (f) => [
      t("Everything in Free, plus:"),
      t("{credits} AI credits a month for each editor, shared by the workspace", {
        credits: formatCredits(f.monthlyCredits),
      }),
      t("Up to {markets} markets across {brands} brands", {
        markets: f.maxMarkets,
        brands: f.maxBrands,
      }),
      t("Editors may change the voice or the terms. All other members are free"),
      t("Git and custom connectors"),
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

/**
 * CTA target for a tier. A self-serve paid tier has `?plan=<id>`, with which the
 * app opens the billing page after signup; Free lands at the app
 * root (no param needed), Enterprise opens a mailto. The self-serve set is read
 * from the generated catalog, so retiring or adding a self-serve plan flows
 * through automatically.
 */
function ctaHref(id: PlanId, facts: PlanFacts): string {
  if (id === "enterprise") return `mailto:${CONTACT_EMAIL}`;
  if (!facts.selfServe) return SIGNUP_URL;
  return signupUrl({ plan: id });
}

type Tier = {
  id: PlanId;
  name: string;
  icon: LucideIcon;
  description: string;
  price: string;
  priceNote: string;
  cta: string;
  ctaHref: string;
  featured?: boolean;
  features: string[];
};

// Tier order follows the generated catalog (free → team → enterprise).
const TIERS: Tier[] = plansCatalog.plans.map((facts): Tier => {
  const id = facts.id as PlanId;
  const m = MARKETING[id];
  return {
    id,
    name: m.name,
    icon: m.icon,
    description: m.description,
    price: m.price,
    priceNote: m.priceNote,
    cta: m.cta,
    ctaHref: ctaHref(id, facts),
    featured: m.featured,
    features: m.features(facts),
  };
});

export function Plans() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_PLANS);
  const ref = useReveal();

  return (
    <section id="pricing" ref={sectionRef} className="border-t border-border/60 bg-secondary/40">
      <div ref={ref} className="reveal mx-auto max-w-6xl px-6 py-24">
        <div className="max-w-3xl">
          <h2 className="font-display text-4xl font-semibold tracking-tight">Plans</h2>
          <p className="mt-4 leading-relaxed text-muted-foreground">
            Paid plans include a monthly allowance of AI credits, refreshed automatically; every new
            workspace starts with a one-time grant of trial credits. Top-up packs are $5 plus VAT
            for 200K credits and never expire, and if you bring your own AI key, those runs use no
            credits at all.
          </p>
        </div>

        <div className="mt-12 grid gap-6 lg:grid-cols-3">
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
                {tier.featured && (
                  <div className="absolute -top-3 left-1/2 -translate-x-1/2 rounded-full bg-primary px-3 py-0.5 text-xs font-medium text-primary-foreground">
                    For teams
                  </div>
                )}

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
                  <div className="text-3xl font-bold">{tier.price}</div>
                  {hasNote && (
                    <div className="mt-1 text-sm text-muted-foreground">{tier.priceNote}</div>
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

        <p className="mt-8 text-center text-sm text-muted-foreground/80">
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
