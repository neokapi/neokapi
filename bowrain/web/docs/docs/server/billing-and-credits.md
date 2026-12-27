---
title: Billing and credits
description: Bowrain's plans, what each one meters (markets, brands, custodian seats, AI credits), the one-time trial grant, top-up packs, trials, and how to manage a subscription.
sidebar_position: 13
---

# Billing and credits

Each plan sets what a workspace can use, the scope of custody it includes and
how many AI credits it gets each month. The workspace owner manages billing in
**Settings**, under **Billing**.

A plan sets:

- the features the workspace can use;
- the scope of custody it includes: markets, brands and custodian seats;
- its monthly allowance of AI credits.

<!--
Plan facts come from bowrain/billing/plans.go (PlanLimits, MonthlyCredits,
FreeTrialGrantCredits, CreditPackCredits, PlanFeatures, DefaultTrialDays). The
landing renders the same facts from the generated
bowrain/web/landing/src/generated/plans.json. When plans.go changes, update
this table in the same change.
-->

## Plans {#plans}

| | **Free** | **Pro** | **Team** | **Enterprise** |
| --- | --- | --- | --- | --- |
| Price | $0 | $25 / month | $20 / seat / month | Custom |
| Monthly AI credits | none (one-time 200K trial credits) | 2M | 8M | Unlimited |
| Markets | 2 | 5 | 25 | Unlimited |
| Brands | 1 | 1 | 3 | Unlimited |
| Custodian seats | none | 1 | 5 | Unlimited |
| Git connectors | no | Yes | Yes | Yes |
| Custom connectors | no | no | Yes | Yes |
| API access | Yes | Yes | Yes | Yes |
| SSO / SAML | no | no | no | Yes |
| Bring your own AI key | Yes | Yes | Yes | Yes |

Free is free forever. Pro and Team are self-serve: a workspace owner subscribes
to them from the app. Enterprise is arranged directly and adds SSO/SAML,
dedicated support, custom agreements, and SLA terms.

Three things are never metered, on any plan:

- **Members.** Viewers, contributors, reviewers and machine tokens are free and
  uncapped, so you can invite everyone who reads the content.
- **Checks.** Every check runs on every plan without limit, including Free.
- **Where rules apply.** You can write different rules for as many products,
  channels and kinds of page as you need. Markets and brands set the plan tier.

### Markets and brands {#markets-and-brands}

A **market** is a name for a group of languages (see
[Context](/server/terminology#markets)). A **brand** has products, and a product has
channels. Markets are the limit workspaces raise most often.

### Custodians {#custodians}

A **custodian** is someone who may change the voice or the terms, for all of the
workspace or for a part of it. Everyone else is a contributor, reviewers included,
and contributors are not metered.

- The seat **comes from the permission**. A member with `manage_voice` or
  `manage_terms` is a custodian, so the billed seat always matches what the person
  can do.
- Bowrain **rejects a grant** that would exceed the plan's custodian allowance
  when it is made, and reports the count and the limit.
- When a plan includes no custodian seats, as after a lapsed trial, existing
  custodian grants are suspended. The voice profile, terms and rules stay as
  they are, and the grants return with the next plan that has seats. Each request that uses a suspended grant, from the web app or
  from an agent through the server's MCP endpoint, adds an `authz.denied` entry
  with the effect `suspend` to the audit log.
- The workspace **owner is always a custodian, without a billed seat**, so approval
  is always possible, even on Free.
- A part of your content that nobody looks after is marked on its card under
  [Where it applies](/server/context#profiles). Builds and runs continue there.

See [Members and roles](/server/members-and-roles#custodians-and-points) for how to
give someone a part of the content.

## AI credits {#ai-credits}

AI work in Bowrain is metered in credits. One credit equals one AI token,
counting both the tokens sent to the model and the tokens it returns.

Paid plans come with a monthly credit allowance. The balance resets on the 1st
of each month at 00:00 UTC to the plan's full allowance, 2M on Pro and 8M on
Team. Enterprise credits are unlimited. Unused monthly credits do not roll
over.

The Free plan has no recurring allowance. Instead, every new workspace receives
a **one-time grant of 200K trial credits** when it is created. Trial credits
never expire, but they also never renew. Once they are spent, a free workspace
restores AI access by upgrading to a paid plan, buying a top-up pack, or
bringing its own AI key.

### What consumes credits {#what-consumes-credits}

Credits are spent by the operations that call an AI model on your behalf:

- **Drafting** in a run, whoever or whatever started it. A push, an uploaded file and
  new content from a connected site start one without a second click, unless the
  project [waits](/server/staying-up-to-date#draft-at-once-or-wait).
- **Inline AI actions** in the editor.
- **Context scans**, which read your content and draft a voice and terms.

Editing, reviewing, running checks, and reading content memory or terms do not
consume credits.

### Bring your own AI key {#bring-your-own-ai-key}

On any plan, you can configure Bowrain to run against your own AI provider key
in **Settings**, under **Connections**. Work that runs on your own key uses no
Bowrain credits. You pay your provider directly.

### Top-up packs {#top-up-packs}

If a workspace needs more credits, the owner can buy a credit pack: 200K
credits for $5. A pack is a one-time purchase, and Bowrain never buys one
automatically. Packs do not expire. Bowrain draws on them last, after the
monthly plan allowance and any remaining trial credits, so a pack stays
available across monthly resets until it is spent.

### When credits run out {#when-credits-run-out}

When the spendable balance (monthly allowance, plus remaining trial credits,
plus any purchased packs) reaches zero, AI operations pause. Bowrain rejects
each AI request and emails the workspace owner. Everything that does not call
an AI model keeps working: editing, review, checks and browsing content.

On a paid plan, AI access returns at the next monthly reset; at any time the
owner can also buy a credit pack or upgrade the plan. Enterprise workspaces
have unlimited credits and are never paused.

The owner of a paid workspace also receives an email warning when the monthly
allowance reaches 80% usage, before it is exhausted.

## Per-seat pricing on Team {#per-seat-pricing-on-team}

The Team plan is priced per seat per month. The seat is the custodian seat
described above: the subscription quantity is the number of custodians the
workspace may hold, up to the plan's allowance of five. Members who are not
custodians are free. The whole workspace shares the monthly credits.

At checkout the quantity defaults to the number of custodians the workspace
already has, and you cannot set it lower. Self-serve checkout covers up to 50
seats. Larger teams use the Enterprise plan.

## Trials {#trials}

Every new workspace starts on a 14-day Pro trial. No card is required to start
it. During the trial the workspace has Pro limits and features, including one
custodian seat, and its AI work draws on the one-time 200K trial credits every
workspace receives at creation. The Pro monthly allowance starts with a paid
subscription.

The trial needs no card and has no Stripe subscription behind it, so you are
not charged when it ends. The workspace moves to the Free plan with its
remaining trial credits, voice profiles, terms and rules. Custodian grants are
suspended until a plan with seats returns. To stay on Pro or move to Team,
subscribe before or after the trial ends.

## Managing your subscription {#managing-your-subscription}

Subscription management is owner-only and runs through Stripe.

- **Subscribe.** From **Billing** in **Settings**, the owner starts
  checkout for Pro or Team. Checkout opens a hosted Stripe page; on completion
  the workspace moves to the new plan.
- **Change plan.** Upgrades take effect immediately; downgrades apply at the end
  of the current billing period.
- **Billing portal.** The owner can open the Stripe customer portal to update
  the payment method, change the plan, view invoices, or cancel. Past invoices
  are also listed in the billing settings.
- **Buy credits.** The owner can purchase a top-up pack at any time from the
  same billing settings.

### If a payment fails {#if-a-payment-fails}

When a recurring payment fails, the subscription is marked **past due** and the
owner is emailed to update the payment method. Update it from the billing portal
to keep the workspace on its plan. If the subscription is ultimately canceled,
by you or by Stripe after repeated failed attempts, the workspace is downgraded
to Free.

## Next steps {#next-steps}

- [Workspaces](/server/workspaces): the unit a plan and its credits apply to.
- [Members and roles](/server/members-and-roles): invite teammates and bind
  custodians to points.
- [Context](/server/context): the points, markets and profiles a plan bounds.
