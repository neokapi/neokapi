import { useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  formatCredits,
  formatMoney,
  PlanCard,
  PlanComparisonTable,
} from "@neokapi/ui";
import type { ComparisonFeature, PlanFeature } from "@neokapi/ui";
import { ChevronDown } from "lucide-react";
import catalog from "../generated/plans.json";

// The prices, the credits, the limits and the features come from plans.json, which
// `go generate ./billing` writes from billing/plans.go. A number is never written
// here. The page has only what the product has. Members and checks have no price on
// any plan.

type CatalogPlan = (typeof catalog.plans)[number];
type PlanId = "free" | "team" | "enterprise";

function planOf(id: PlanId): CatalogPlan {
  const plan = catalog.plans.find((p) => p.id === id);
  if (!plan) throw new Error(`plans.json has no plan ${id}`);
  return plan;
}

const free = planOf("free");
const team = planOf("team");
const enterprise = planOf("enterprise");

const UNLIMITED = -1;
const CONTACT = "mailto:hello@bowrain.cloud";

/** A price in the catalog, which is in cents of a US dollar. */
const dollars = (cents: number | null) => formatMoney(cents ?? 0, "usd", true);

function limit(value: number): string {
  return value === UNLIMITED ? t("Unlimited") : String(value);
}

function limitsText(plan: CatalogPlan): string {
  return t(
    "{markets, plural, one {# market} other {# markets}}, {brands, plural, one {# brand} other {# brands}}",
    { markets: plan.maxMarkets, brands: plan.maxBrands },
  );
}

/** A row that is yes or no for each plan. */
function featureRow(label: string, feature: string): ComparisonFeature {
  return {
    label,
    values: {
      free: free.features.includes(feature),
      team: team.features.includes(feature),
      enterprise: enterprise.features.includes(feature),
    },
  };
}

function freeFeatures(): PlanFeature[] {
  return [
    { label: limitsText(free), included: true },
    {
      label: t("{count, plural, one {# project} other {# projects}}", {
        count: catalog.freeProjects,
      }),
      included: true,
    },
    { label: t("One editor, the owner"), included: true },
    { label: t("Unlimited members"), included: true },
    { label: t("Bring your own AI key"), included: true },
    { label: t("API access"), included: free.features.includes("api-access") },
    { label: t("Git connectors"), included: free.features.includes("connectors-git") },
  ];
}

function teamFeatures(): PlanFeature[] {
  return [
    { label: t("Everything in Free"), included: true },
    { label: limitsText(team), included: true },
    { label: t("As many editors as you pay for"), included: true },
    {
      label: t("Git and custom connectors"),
      included:
        team.features.includes("connectors-git") && team.features.includes("connectors-custom"),
    },
    { label: t("SSO/SAML"), included: team.features.includes("sso-saml") },
  ];
}

function enterpriseFeatures(): PlanFeature[] {
  return [
    { label: t("Everything in Team"), included: true },
    { label: t("Unlimited markets, brands and editors"), included: true },
    { label: t("SSO/SAML"), included: enterprise.features.includes("sso-saml") },
    { label: t("Dedicated support"), included: true },
    { label: t("Custom agreements"), included: true },
    { label: t("SLA guarantees"), included: true },
  ];
}

function comparison(): ComparisonFeature[] {
  const everyPlan = { free: true, team: true, enterprise: true };
  return [
    {
      label: t("AI credits"),
      values: {
        free: t("{credits}, once", { credits: formatCredits(catalog.trialGrantCredits) }),
        team: t("{credits} a month for each editor", {
          credits: formatCredits(team.monthlyCredits),
        }),
        enterprise: t("Unlimited"),
      },
    },
    {
      label: t("Members"),
      values: { free: t("Unlimited"), team: t("Unlimited"), enterprise: t("Unlimited") },
    },
    {
      label: t("Editors"),
      values: {
        free: t("The owner"),
        team: t("{price} a month each", { price: dollars(team.priceCents) }),
        enterprise: limit(enterprise.maxEditors),
      },
    },
    {
      label: t("Markets"),
      values: {
        free: limit(free.maxMarkets),
        team: limit(team.maxMarkets),
        enterprise: limit(enterprise.maxMarkets),
      },
    },
    {
      label: t("Brands"),
      values: {
        free: limit(free.maxBrands),
        team: limit(team.maxBrands),
        enterprise: limit(enterprise.maxBrands),
      },
    },
    {
      label: t("Projects"),
      values: {
        free: String(catalog.freeProjects),
        team: t("Unlimited"),
        enterprise: t("Unlimited"),
      },
    },
    featureRow(t("Git connectors"), "connectors-git"),
    featureRow(t("Custom connectors"), "connectors-custom"),
    featureRow(t("API access"), "api-access"),
    { label: t("Bring your own AI key"), values: everyPlan },
    featureRow(t("SSO/SAML"), "sso-saml"),
  ];
}

function questions(): { q: string; a: string }[] {
  const price = dollars(team.priceCents);
  const monthly = formatCredits(team.monthlyCredits);
  const trial = formatCredits(catalog.trialGrantCredits);
  const pack = formatCredits(catalog.creditPack.credits);
  const packPrice = dollars(catalog.creditPack.priceCents);
  return [
    {
      q: t("What do you pay for on Team?"),
      a: t(
        "You pay {price} a month for each editor, plus VAT where it applies. An editor is a person who may change the voice or the terms, for all of your content or a part of it: the owner, workspace admins, project admins, and everybody with a role that has one of these permissions. All other members are free, translators and reviewers included.",
        { price },
      ),
    },
    {
      q: t("Can I add and remove editors at any time?"),
      a: t(
        "Yes, on the Billing page of your workspace. A new seat starts at once: you pay for the rest of the month, and get its credits for the same time. Fewer seats, or a cancelled plan, apply at the end of the month you have paid for.",
      ),
    },
    {
      q: t("How do the monthly credits work?"),
      a: t(
        "One credit is one AI token, sent or returned. On the 1st of each month at 00:00 UTC, a workspace on Team gets {monthly} credits for each editor, and the whole workspace shares them. Unused monthly credits expire.",
        { monthly },
      ),
    },
    {
      q: t("Which credits does a workspace on Free get?"),
      a: t(
        "Your account gets {trial} trial credits once, in the first workspace that you create. They do not expire. A workspace that you create later starts without credits.",
        { trial },
      ),
    },
    {
      q: t("What happens when the credits run out?"),
      a: t(
        "AI work pauses, and everything else continues. On Team it starts again on the 1st of the month. On every plan you can buy a credit pack: {pack} credits for {packPrice} plus VAT, which do not expire. Nothing is ever bought by itself.",
        { pack, packPrice },
      ),
    },
    {
      q: t("Can I use my own AI key?"),
      a: t(
        "Yes, on every plan. Drafting and work with terms then run on your key and use no credits, and you pay your provider. A context scan that you start and a rewrite in the phone app still run on Bowrain's AI.",
      ),
    },
    {
      q: t("Is there a free trial?"),
      a: t(
        "Yes. The first workspace of your account starts with {days} days of Team, without a card. Its AI work uses the {trial} trial credits. After the trial it moves to Free and keeps its content, voice, terms and the credits that are left.",
        { days: catalog.trialDays, trial },
      ),
    },
    {
      q: t("Who do I buy from?"),
      a: t(
        "You buy from Link, a company of Stripe. Link adds the VAT and sends you the receipt, with the name “Sold through Link”.",
      ),
    },
  ];
}

function Question({ question, answer }: { question: string; answer: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full cursor-pointer items-center justify-between py-3 text-left text-sm font-medium text-foreground transition-colors hover:text-primary">
        {question}
        <ChevronDown
          aria-hidden
          className={`h-4 w-4 text-muted-foreground transition-transform ${open ? "rotate-180" : ""}`}
        />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <p className="pb-3 text-sm leading-relaxed text-muted-foreground">{answer}</p>
      </CollapsibleContent>
    </Collapsible>
  );
}

export function PricingRoute() {
  return (
    <div className="mx-auto max-w-6xl px-4 py-12">
      <div className="mb-12 text-center">
        <h1 className="text-3xl font-bold text-foreground sm:text-4xl">Plans and prices</h1>
        <p className="mt-3 text-lg text-muted-foreground">
          Start on Free. On Team you pay for each editor, and all other members are free.
        </p>
      </div>

      <div className="mb-16 grid grid-cols-1 gap-6 sm:grid-cols-2 lg:grid-cols-3">
        <PlanCard
          plan="free"
          name="Free"
          price={dollars(free.priceCents)}
          description={t("For trying Bowrain, or a small project")}
          credits={t("{credits} trial credits, once for each account", {
            credits: formatCredits(catalog.trialGrantCredits),
          })}
          features={freeFeatures()}
          ctaLabel={t("Get started")}
          onSelect={() => (window.location.href = "/api/v1/auth/login")}
        />
        <PlanCard
          plan="team"
          name="Team"
          price={dollars(team.priceCents)}
          period={t("editor/mo")}
          description={t("Plus VAT where it applies")}
          credits={t("{credits} credits a month for each editor", {
            credits: formatCredits(team.monthlyCredits),
          })}
          recommended
          features={teamFeatures()}
          ctaLabel={t("Start with Team")}
          onSelect={() => (window.location.href = "/?plan=team")}
        />
        <PlanCard
          plan="enterprise"
          name="Enterprise"
          price={t("Custom")}
          description={t("For large organizations")}
          credits={t("Unlimited credits")}
          features={enterpriseFeatures()}
          ctaLabel={t("Contact sales")}
          onSelect={() => (window.location.href = CONTACT)}
        />
      </div>

      <div className="mb-16">
        <h2 className="mb-6 text-center text-xl font-semibold text-foreground">
          Compare the plans
        </h2>
        <PlanComparisonTable features={comparison()} />
      </div>

      <div className="mx-auto max-w-2xl">
        <h2 className="mb-6 text-center text-xl font-semibold text-foreground">
          Frequently asked questions
        </h2>
        <div className="divide-y divide-border">
          {questions().map((item) => (
            <Question key={item.q} question={item.q} answer={item.a} />
          ))}
        </div>
      </div>
    </div>
  );
}
