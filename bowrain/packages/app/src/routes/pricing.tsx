import { useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  formatCredits,
  formatMoney,
  limitTexts,
  monthlyCreditsText,
  PlanCard,
  PlanComparisonTable,
  useApi,
} from "@neokapi/ui";
import type { ComparisonFeature, PlanFeature } from "@neokapi/ui";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import catalog from "../generated/plans.json";
import { paymentOpenQueryOptions } from "../queries";

// The plans with their prices, credits, limits and features come from plans.json, which
// `go generate ./billing` writes from billing/plans.go. A number is never written
// here. The page has only what the product has.

type CatalogPlan = (typeof catalog.plans)[number];

const UNLIMITED = -1;
const CONTACT = "mailto:hello@bowrain.cloud";

/** What the page has about a plan beside the catalog. */
interface PlanText {
  description: string;
  /** What only this plan has, below the limits and the features of the catalog. */
  extras?: string[];
}

/** The text of each plan, by its id. */
export const PLAN_TEXTS: Record<string, () => PlanText> = {
  pro: () => ({ description: t("For one person") }),
  team: () => ({ description: t("For everyone in a workspace") }),
  enterprise: () => ({
    description: t("For large organizations"),
    extras: [t("Dedicated support"), t("Custom agreements"), t("SLA guarantees")],
  }),
};

/** The plans that a person can buy on the page. The others are sold by hand. */
const sold = catalog.plans.filter((plan) => plan.selfServe);

/** A price in the catalog, which is in cents of a US dollar. */
const dollars = (cents: number | null) => formatMoney(cents ?? 0, "usd", true);

function limit(value: number): string {
  return value === UNLIMITED ? t("Unlimited") : String(value);
}

/** A few words for each plan on sale, for a sentence: "$9 for Pro, $49 for Team". */
function listOfSold(text: (plan: CatalogPlan) => string): string {
  return sold.map(text).join(", ");
}

function planFeatures(plan: CatalogPlan): PlanFeature[] {
  const has = (feature: string) => plan.features.includes(feature);
  const limits = limitTexts({
    max_members: plan.maxMembers,
    max_markets: plan.maxMarkets,
    max_brands: plan.maxBrands,
  });
  const included = [...limits, t("Unlimited projects"), t("Bring your own AI key")];
  return [
    ...included.map((label) => ({ label, included: true })),
    { label: t("API access"), included: has("api-access") },
    {
      label: t("Git and custom connectors"),
      included: has("connectors-git") && has("connectors-custom"),
    },
    { label: t("SSO/SAML"), included: has("sso-saml") },
    ...(PLAN_TEXTS[plan.id]?.().extras ?? []).map((label) => ({ label, included: true })),
  ];
}

/** A row with what each plan has. */
function row(label: string, value: (plan: CatalogPlan) => string | boolean): ComparisonFeature {
  return { label, values: Object.fromEntries(catalog.plans.map((p) => [p.id, value(p)])) };
}

function comparison(): ComparisonFeature[] {
  const feature = (id: string) => (plan: CatalogPlan) => plan.features.includes(id);
  return [
    row(t("Price"), (p) =>
      p.selfServe
        ? t("{price} a month for each workspace", { price: dollars(p.priceCents) })
        : t("Agreed with you"),
    ),
    row(t("AI credits"), (p) =>
      p.selfServe
        ? t("{credits} each month", { credits: formatCredits(p.monthlyCredits) })
        : t("Agreed with you"),
    ),
    row(t("Members"), (p) => limit(p.maxMembers)),
    row(t("Markets"), (p) => limit(p.maxMarkets)),
    row(t("Brands"), (p) => limit(p.maxBrands)),
    row(t("Projects"), () => t("Unlimited")),
    row(t("Git connectors"), feature("connectors-git")),
    row(t("Custom connectors"), feature("connectors-custom")),
    row(t("API access"), feature("api-access")),
    row(t("Bring your own AI key"), () => true),
    row(t("SSO/SAML"), feature("sso-saml")),
  ];
}

/** The questions, with the answers for a server that does or does not take payments. */
function questions(paymentClosed: boolean): { q: string; a: string }[] {
  const prices = listOfSold((p) =>
    t("{price} for {plan}", { price: dollars(p.priceCents), plan: p.name }),
  );
  const monthly = listOfSold((p) =>
    t("{credits} on {plan}", { credits: formatCredits(p.monthlyCredits), plan: p.name }),
  );
  const trial = formatCredits(catalog.trialGrantCredits);
  const pack = formatCredits(catalog.creditPack.credits);
  const packPrice = dollars(catalog.creditPack.priceCents);
  return [
    {
      q: t("How does the trial work?"),
      a: [
        t(
          "The first workspace of your account starts with {days} free days and {trial} AI credits.",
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
      q: t("What do you pay for?"),
      a: t(
        "You pay for each workspace by the month: {prices}, plus VAT where it applies. The people in the workspace have no price of their own, whatever their role is.",
        { prices },
      ),
    },
    {
      q: t("Can I change to another plan?"),
      a: t(
        "Yes, on the Billing page of your workspace. A higher plan starts at once, and you pay less for its first month by what is left of the month you have paid for. A lower plan starts at the end of that month.",
      ),
    },
    {
      q: t("Can I cancel at any time?"),
      a: t(
        "Yes, on the Billing page of your workspace. A cancelled plan goes on until the end of the month you have paid for. After that, the workspace is read-only, and nothing is deleted.",
      ),
    },
    {
      q: t("How do the monthly credits work?"),
      a: t(
        "One credit is one AI token, sent or returned. With each monthly payment, a workspace gets the AI credits of its plan: {monthly}. Everyone in the workspace shares them. They last until the next payment, and unused ones then expire.",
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
        t("AI work pauses, and everything else continues. It starts again with the next payment."),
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

/** One plan, with the way to buy it or to ask for it. */
function CatalogCard({ plan, paymentClosed }: { plan: CatalogPlan; paymentClosed: boolean }) {
  const text = PLAN_TEXTS[plan.id]?.();
  const shared = {
    name: plan.name,
    description: text?.description,
    features: planFeatures(plan),
  };
  if (!plan.selfServe) {
    return (
      <PlanCard
        {...shared}
        price={t("Custom")}
        credits={t("Additional AI credits")}
        ctaLabel={t("Contact sales")}
        onSelect={() => (window.location.href = CONTACT)}
      />
    );
  }
  return (
    <PlanCard
      {...shared}
      price={dollars(plan.priceCents)}
      period={t("a month plus VAT")}
      credits={monthlyCreditsText(plan.monthlyCredits)}
      recommended={plan.id === catalog.trialPlan}
      ctaLabel={t("Start your trial")}
      // The start page signs the person in and opens the payment for the plan.
      onSelect={() =>
        (window.location.href = paymentClosed ? "/api/v1/auth/login" : `/?plan=${plan.id}`)
      }
    />
  );
}

export function PricingRoute() {
  const { data: paymentOpen } = useQuery(paymentOpenQueryOptions(useApi()));
  const paymentClosed = paymentOpen === false;
  const trialPlan = catalog.plans.find((p) => p.id === catalog.trialPlan)?.name ?? "";
  return (
    <div className="mx-auto max-w-6xl px-4 py-12">
      <div className="mb-12 text-center">
        <h1 className="text-3xl font-bold text-foreground sm:text-4xl">Plans and prices</h1>
        <p className="mt-3 text-lg text-muted-foreground">
          {paymentClosed
            ? t("Try {plan} for {days} days, without a card.", {
                plan: trialPlan,
                days: catalog.trialDays,
              })
            : t("Start with {days} free days. You need a card.", { days: catalog.trialDays })}
        </p>
        {paymentClosed && <p className="mt-1 text-sm text-muted-foreground">{noEndText()}</p>}
      </div>

      <div className="mb-16 grid gap-6 sm:grid-cols-[repeat(auto-fit,minmax(16rem,1fr))]">
        {catalog.plans.map((plan) => (
          <CatalogCard key={plan.id} plan={plan} paymentClosed={paymentClosed} />
        ))}
      </div>

      <div className="mb-16">
        <h2 className="mb-6 text-center text-xl font-semibold text-foreground">
          Compare the plans
        </h2>
        <PlanComparisonTable
          plans={catalog.plans}
          features={comparison()}
          recommendedPlan={catalog.trialPlan}
        />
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
