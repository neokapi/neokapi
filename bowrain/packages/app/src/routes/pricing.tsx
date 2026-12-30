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
  useApi,
} from "@neokapi/ui";
import type { ComparisonFeature, PlanFeature } from "@neokapi/ui";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import catalog from "../generated/plans.json";
import { paymentOpenQueryOptions } from "../queries";

// The prices, the credits, the limits and the features come from plans.json, which
// `go generate ./billing` writes from billing/plans.go. A number is never written
// here. The page has only what the product has. Members and checks have no price on
// any plan.

type CatalogPlan = (typeof catalog.plans)[number];
type PlanId = "team" | "enterprise";

function planOf(id: PlanId): CatalogPlan {
  const plan = catalog.plans.find((p) => p.id === id);
  if (!plan) throw new Error(`plans.json has no plan ${id}`);
  return plan;
}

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
      team: team.features.includes(feature),
      enterprise: enterprise.features.includes(feature),
    },
  };
}

function teamFeatures(): PlanFeature[] {
  return [
    { label: t("Only editors take a seat"), included: true },
    { label: t("Everybody else is free"), included: true },
    { label: limitsText(team), included: true },
    { label: t("Unlimited projects"), included: true },
    { label: t("Unlimited members"), included: true },
    { label: t("Bring your own AI key"), included: true },
    { label: t("API access"), included: team.features.includes("api-access") },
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
  const everyPlan = { team: true, enterprise: true };
  const unlimited = { team: t("Unlimited"), enterprise: t("Unlimited") };
  return [
    {
      label: t("AI credits"),
      values: {
        team: t("{credits} per seat each month", {
          credits: formatCredits(team.monthlyCredits),
        }),
        enterprise: t("Agreed with you"),
      },
    },
    { label: t("Members"), values: unlimited },
    {
      label: t("Editors"),
      values: {
        team: t("{price} per seat per month", { price: dollars(team.priceCents) }),
        enterprise: t("Unlimited"),
      },
    },
    {
      label: t("Markets"),
      values: { team: limit(team.maxMarkets), enterprise: limit(enterprise.maxMarkets) },
    },
    {
      label: t("Brands"),
      values: { team: limit(team.maxBrands), enterprise: limit(enterprise.maxBrands) },
    },
    { label: t("Projects"), values: unlimited },
    featureRow(t("Git connectors"), "connectors-git"),
    featureRow(t("Custom connectors"), "connectors-custom"),
    featureRow(t("API access"), "api-access"),
    { label: t("Bring your own AI key"), values: everyPlan },
    featureRow(t("SSO/SAML"), "sso-saml"),
  ];
}

/** The questions, with the answers for a server that does or does not take payments. */
function questions(paymentClosed: boolean): { q: string; a: string }[] {
  const price = dollars(team.priceCents);
  const monthly = formatCredits(team.monthlyCredits);
  const trial = formatCredits(catalog.trialGrantCredits);
  const pack = formatCredits(catalog.creditPack.credits);
  const packPrice = dollars(catalog.creditPack.priceCents);
  return [
    {
      q: t("How does the trial work?"),
      a: [
        t(
          "The first workspace of your account starts with {days} days of Team and {trial} AI credits.",
          { days: catalog.trialDays, trial },
        ),
        paymentClosed
          ? t("You need no card.")
          : t(
              "The trial starts when you enter a card, and the first payment is on the day the trial ends. If you cancel before that, you pay nothing. The trial credits need a card, and each card gives them once.",
            ),
        t(
          "Without a subscription, the workspace is read-only after the trial. You can still read, search, download and export everything, and kapi pull works. Nothing is deleted.",
        ),
        paymentClosed && noEndText(),
      ]
        .filter(Boolean)
        .join(" "),
    },
    {
      q: t("What do you pay for on Team?"),
      a: t(
        "You pay {price} per seat per month, plus VAT where it applies. Only editors take a seat. An editor is a person who may change the voice or the terms, for all of your content or a part of it: the owner, workspace admins, project admins, and everybody with a role that has one of these permissions. Translators, reviewers and everybody else are free.",
        { price },
      ),
    },
    {
      q: t("Can I add and remove editors at any time?"),
      a: t(
        "Yes, on the Billing page of your workspace. A new seat starts at once: you pay for the rest of the month, and get its credits for the same time. Fewer seats, or a cancelled plan, apply at the end of the month you have paid for. After a cancelled plan ends, the workspace is read-only, and nothing is deleted.",
      ),
    },
    {
      q: t("How do the monthly credits work?"),
      a: t(
        "One credit is one AI token, sent or returned. With each monthly payment, a workspace on Team gets {monthly} AI credits per seat, shared by the workspace. They last until the next payment, and unused ones then expire.",
        { monthly },
      ),
    },
    {
      q: t("Can I create more workspaces?"),
      a: paymentClosed
        ? t(
            "Yes. Payment is not open yet, so a further workspace needs no subscription. It has no AI credits.",
          )
        : t(
            "Yes. A further workspace has no trial and no credits. It needs a subscription before its first change.",
          ),
    },
    {
      q: t("What happens when the credits run out?"),
      a: [
        t(
          "AI work pauses, and everything else continues. On Team it starts again with the next payment.",
        ),
        paymentClosed
          ? t("Credit packs are not for sale yet.")
          : t(
              "You can also buy a credit pack: {pack} credits for {packPrice} plus VAT, which do not expire. Nothing is ever bought by itself.",
              { pack, packPrice },
            ),
      ].join(" "),
    },
    {
      q: t("Can I use my own AI key?"),
      a: t(
        "Yes, in the trial and on every plan. Drafting and work with terms then run on your key and use no credits, and you pay your provider. A context scan that you start and a rewrite in the phone app still run on Bowrain's AI.",
      ),
    },
    {
      q: t("Who takes my payment?"),
      a: t(
        "Link, a company of Stripe, takes the payment for us. It adds the VAT and sends you the receipt, with the name “Sold through Link”.",
      ),
    },
  ];
}

/** The trial on a server that takes no payments. */
function noEndText(): string {
  return t("Payment is not open yet. Until then, your trial does not end.");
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
  const { data: paymentOpen } = useQuery(paymentOpenQueryOptions(useApi()));
  const paymentClosed = paymentOpen === false;
  return (
    <div className="mx-auto max-w-6xl px-4 py-12">
      <div className="mb-12 text-center">
        <h1 className="text-3xl font-bold text-foreground sm:text-4xl">Plans and prices</h1>
        <p className="mt-3 text-lg text-muted-foreground">
          {paymentClosed
            ? t("Try Team for {days} days, without a card.", { days: catalog.trialDays })
            : t("Start with {days} free days. You need a card.", { days: catalog.trialDays })}
        </p>
        {paymentClosed && <p className="mt-1 text-sm text-muted-foreground">{noEndText()}</p>}
      </div>

      <div className="mb-16 mx-auto grid max-w-4xl grid-cols-1 gap-6 sm:grid-cols-2">
        <PlanCard
          plan="team"
          name="Team"
          price={dollars(team.priceCents)}
          period={t("per seat per month")}
          description={t("Plus VAT where it applies")}
          credits={t("{credits} AI credits per seat each month, shared by the workspace", {
            credits: formatCredits(team.monthlyCredits),
          })}
          recommended
          features={teamFeatures()}
          ctaLabel={t("Start your trial")}
          onSelect={() => (window.location.href = "/api/v1/auth/login")}
        />
        <PlanCard
          plan="enterprise"
          name="Enterprise"
          price={t("Custom")}
          description={t("For large organizations")}
          credits={t("Additional AI credits")}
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
          {questions(paymentClosed).map((item) => (
            <Question key={item.q} question={item.q} answer={item.a} />
          ))}
        </div>
      </div>
    </div>
  );
}
