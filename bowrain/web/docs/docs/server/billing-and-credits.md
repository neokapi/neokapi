---
title: Billing and credits
description: What each plan includes, what uses AI credits, what happens when they run out, and how to change your plan.
sidebar_position: 13
keywords: [billing, plan, price, credits, trial, custodian seats, markets, brands, credit pack, top-up, invoice, payment, bowrain]
---

# Billing and credits

This page is for the owner of a workspace, who manages the plan in **Settings**, under
**Billing**.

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

Free is free forever. The owner subscribes to Pro and Team in the app. Enterprise is arranged
directly and adds dedicated support, custom agreements and SLA terms.

Three things are never metered, on any plan:

- **Members.** Viewers, contributors, reviewers and machine tokens are free and uncapped.
- **Checks.** Every check runs without limit.
- **Where rules apply.** You can write different rules for as many products, channels and
  kinds of page as you need.

### Markets and brands {#markets-and-brands}

A **market** is a name for a [group of languages](/server/terminology#markets). A **brand**
has products, and a product has channels.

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

## Per-seat pricing on Team {#per-seat-pricing-on-team}

The Team plan is priced per seat per month. The seat is the custodian seat
described above: the subscription quantity is the number of custodians the
workspace may hold, up to the plan's allowance of five. Members who are not
custodians are free. The whole workspace shares the monthly credits.

At checkout the quantity defaults to the number of custodians the workspace
already has, and you cannot set it lower. Self-serve checkout covers up to 50
seats. Larger teams use the Enterprise plan.

## AI credits {#ai-credits}

One credit is one AI token. Both the tokens sent to the model and the tokens it returns
count.

### What uses credits {#what-consumes-credits}

| Uses credits | When it starts |
| --- | --- |
| Drafting translations in a run | By itself after a push, an uploaded file or new content from a connected site, unless the project [waits](/server/staying-up-to-date#draft-at-once-or-wait). Also when somebody starts a run |
| Reading new content for terms, and proposing them in your languages | By itself, after a push or when a language is added. Also when somebody starts it |
| A [context scan](/server/context-scan#credits-and-quota) | When somebody starts one |
| **Suggest a rewrite** in the [phone app](/server/review-on-your-phone#fix-a-translation) | When somebody taps it |
| An AI step in a flow that an [automation](/server/automation) runs | With the automation |

Editing, reviewing, checks, and reading content memory or terms use no credits.

**Billing** lists each use, with its date and the credits left.

### Which credits are used first {#top-up-packs}

| Order | Credits | When they end |
| --- | --- | --- |
| 1 | The monthly allowance of a paid plan | On the 1st of each month at 00:00 UTC, when the new allowance starts. Unused credits do not carry over |
| 2 | The 200K trial credits each new workspace gets once | They do not end, and they do not renew |
| 3 | Credit packs: 200K credits for $5, a one-time purchase | They do not end |

To buy a pack, the owner selects **Buy credits**. Bowrain never buys one by itself.

### Use your own AI key {#bring-your-own-ai-key}

On any plan, you can add the key of your own AI provider in **Settings**, under
**Connections**. Work that runs on your own key uses no Bowrain credits, and you pay the
provider directly.

Context scans and the reading of new content for terms always run on Bowrain's AI, so they
use credits also when you have a key.

### When credits run out {#when-credits-run-out}

AI work pauses, and the owner gets an email. Everything else continues: editing, review,
checks and browsing.

| Your plan | How AI work starts again |
| --- | --- |
| Free, or the trial | Buy a pack, subscribe to a paid plan, or add your own AI key |
| Pro or Team | Wait for the 1st of the month, buy a pack, move to a higher plan, or add your own AI key |
| Enterprise | Credits are unlimited, so AI work never pauses |

The owner of a paid workspace also gets an email when 80% of the monthly allowance is used.

## The trial {#trials}

Every new workspace starts with 14 days of Pro, without a card. It has the limits and
features of Pro, including one custodian seat. Its AI work uses the 200K trial credits. The
monthly allowance of Pro starts with a paid subscription.

You are not charged when the trial ends. The workspace moves to Free and keeps its remaining
trial credits, voice profiles, terms and rules. Custodian grants are suspended until a plan
with seats returns. You can subscribe before or after the trial ends.

## Change or cancel your plan {#managing-your-subscription}

Only the owner can do this. The payment pages are Stripe's.

| To | Under **Billing** | It takes effect |
| --- | --- | --- |
| Subscribe | Select the plan, and pay | When the payment is complete |
| Move to a higher plan | **Manage Subscription** | At once |
| Move to a lower plan | **Manage Subscription** | At the end of the period you paid for |
| Change the card, or cancel | **Manage Subscription** | |

Your invoices are under **Billing** and in **Manage Subscription**.

### If a payment fails {#if-a-payment-fails}

The subscription is marked **past due**, and the owner gets an email. Update the card in
**Manage Subscription** to stay on the plan. If the subscription is canceled, by you or by
Stripe after repeated failed payments, the workspace moves to Free.

## Related {#related}

- [Members and roles](/server/members-and-roles#custodians-and-points): make somebody a
  custodian
- [How content stays up to date](/server/staying-up-to-date): choose when Bowrain drafts
- [Why drafting waits](/server/runs#held-work)
