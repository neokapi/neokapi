import { useState } from "react";
import {
  PlanCard,
  PlanComparisonTable,
  Collapsible,
  CollapsibleTrigger,
  CollapsibleContent,
} from "@neokapi/ui";
import type { ComparisonFeature, PlanFeature } from "@neokapi/ui";
import { ChevronDown } from "lucide-react";

// ---------------------------------------------------------------------------
// Plan data
// ---------------------------------------------------------------------------

// Only capabilities the product has and gates. The numbers and flags mirror
// billing/plans.go (PlanLimits, PlanFeatures, MonthlyAllowance). Members, checks
// and projects are not on this page because no plan is priced on them.
const freePlanFeatures: PlanFeature[] = [
  { label: "2 markets, 1 brand", included: true },
  { label: "One editor, the owner", included: true },
  { label: "Unlimited members", included: true },
  { label: "Bring your own AI key (no credits used)", included: true },
  { label: "API access", included: true },
  { label: "Git connectors", included: false },
];

const teamPlanFeatures: PlanFeature[] = [
  { label: "Everything in Free", included: true },
  { label: "25 markets, 3 brands", included: true },
  { label: "As many editors as you pay for", included: true },
  { label: "Git and custom connectors", included: true },
  { label: "SSO/SAML", included: false },
];

const enterprisePlanFeatures: PlanFeature[] = [
  { label: "Everything in Team", included: true },
  { label: "Unlimited markets, brands and editors", included: true },
  { label: "SSO/SAML", included: true },
  { label: "Dedicated support", included: true },
  { label: "Custom agreements", included: true },
  { label: "SLA guarantees", included: true },
];

const comparisonFeatures: ComparisonFeature[] = [
  {
    label: "Monthly AI Credits",
    values: { free: "200K one-time", team: "3M for each editor", enterprise: "Unlimited" },
  },
  {
    label: "Members",
    values: { free: "Unlimited", team: "Unlimited", enterprise: "Unlimited" },
  },
  {
    label: "Editors",
    values: { free: "The owner", team: "$20 a month each", enterprise: "Unlimited" },
  },
  {
    label: "Markets",
    values: { free: "2", team: "25", enterprise: "Unlimited" },
  },
  {
    label: "Brands",
    values: { free: "1", team: "3", enterprise: "Unlimited" },
  },
  {
    label: "Git Connectors",
    values: { free: false, team: true, enterprise: true },
  },
  {
    label: "Custom Connectors",
    values: { free: false, team: true, enterprise: true },
  },
  {
    label: "API Access",
    values: { free: true, team: true, enterprise: true },
  },
  {
    label: "Bring your own AI key",
    values: { free: true, team: true, enterprise: true },
  },
  {
    label: "SSO/SAML",
    values: { free: false, team: false, enterprise: true },
  },
];

const faqItems = [
  {
    q: "How do monthly credits work?",
    a: "On the 1st of each month at 00:00 UTC, the credit balance of a Team workspace resets to 3M credits for each editor. The whole workspace shares them. One credit equals one AI token (input or output). AI translation and quality checks consume 1 credit per token.",
  },
  {
    q: "How do credits work on the Free plan?",
    a: "Every new workspace receives a one-time grant of 200K trial credits. They never expire, but they also don't renew. Once spent, you can upgrade to Team with a monthly allowance, buy a credit pack, or bring your own AI key.",
  },
  {
    q: "What happens when I run out of credits?",
    a: "AI features pause. On Team they resume at the next monthly reset; you can also buy a credit pack ($5 plus VAT for 200K credits) at any time, and nothing is ever purchased automatically on your behalf.",
  },
  {
    q: "Can I use my own AI provider key?",
    a: "Yes, on every plan including Free. Work that runs on your own key uses no credits at all: you pay your provider directly, and Bowrain's credit balance stays untouched.",
  },
  {
    q: "What do you pay for on the Team plan?",
    a: "You pay $20 a month for each editor, plus VAT where it applies. An editor is a person who may change the voice or the terms, for all of your content or a part of it: the owner, workspace admins, project admins, and everybody with a role that includes these permissions. All other members are free, translators and reviewers included.",
  },
  {
    q: "Can I add and remove editors at any time?",
    a: "Yes, on the Billing page of your workspace. A new seat starts at once: you pay for the rest of the month, and get its credits for the same time. Fewer seats, or a cancelled plan, apply at the end of the month you have paid for.",
  },
  {
    q: "Who do I buy from?",
    a: "You buy from Link, a company of Stripe. Link adds the VAT and sends you the receipt, with the name “Sold through Link”.",
  },
  {
    q: "Do unused credits roll over?",
    a: "Monthly plan credits do not roll over. They reset on the 1st of each month, which keeps costs predictable. Trial credits and credit packs are different: they never expire, and packs are only drawn from after your plan and trial credits run out.",
  },
  {
    q: "Is there a free trial?",
    a: "Every workspace that you create starts with a 14-day trial of Team, no card required, plus the one-time 200K trial credits. Your personal workspace starts on Free, with the same trial credits. When the trial ends, the workspace moves to the Free plan and keeps whatever trial credits remain, along with full access to the translation editor. The owner can then still change the voice and the terms.",
  },
];

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

function FAQItem({ question, answer }: { question: string; answer: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full items-center justify-between py-3 text-left text-sm font-medium text-foreground hover:text-primary transition-colors cursor-pointer">
        {question}
        <ChevronDown
          className={`h-4 w-4 text-muted-foreground transition-transform ${open ? "rotate-180" : ""}`}
        />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <p className="pb-3 text-sm text-muted-foreground leading-relaxed">{answer}</p>
      </CollapsibleContent>
    </Collapsible>
  );
}

export function PricingRoute() {
  return (
    <div className="mx-auto max-w-6xl px-4 py-12">
      {/* Header */}
      <div className="text-center mb-12">
        <h1 className="text-3xl font-bold text-foreground sm:text-4xl">
          Simple, transparent pricing
        </h1>
        <p className="mt-3 text-lg text-muted-foreground">
          Start free. Scale as you grow. Monthly credits keep costs predictable.
        </p>
      </div>

      {/* Plan Cards */}
      <div className="grid grid-cols-1 gap-6 sm:grid-cols-2 lg:grid-cols-3 mb-16">
        <PlanCard
          plan="free"
          name="Free"
          price="$0"
          description="For trying the platform, or a small project"
          credits="200K one-time trial credits"
          features={freePlanFeatures}
          ctaLabel="Get Started"
          onSelect={() => (window.location.href = "/api/v1/auth/login")}
        />
        <PlanCard
          plan="team"
          name="Team"
          price="$20"
          period="editor/mo"
          description="Plus VAT where it applies"
          credits="3M credits / month for each editor"
          recommended
          features={teamPlanFeatures}
          ctaLabel="Start with Team"
        />
        <PlanCard
          plan="enterprise"
          name="Enterprise"
          price="Custom"
          description="For large organizations"
          credits="Unlimited credits"
          features={enterprisePlanFeatures}
          ctaLabel="Contact Sales"
        />
      </div>

      {/* Comparison Table */}
      <div className="mb-16">
        <h2 className="text-xl font-semibold text-foreground mb-6 text-center">
          Compare all features
        </h2>
        <PlanComparisonTable features={comparisonFeatures} />
      </div>

      {/* FAQ */}
      <div className="mx-auto max-w-2xl">
        <h2 className="text-xl font-semibold text-foreground mb-6 text-center">
          Frequently asked questions
        </h2>
        <div className="divide-y divide-border">
          {faqItems.map((item) => (
            <FAQItem key={item.q} question={item.q} answer={item.a} />
          ))}
        </div>
      </div>
    </div>
  );
}
