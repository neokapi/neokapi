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
| Price | $0 | $25 / month | $20 / custodian / month | Custom |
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

A **custodian** is a member who may change the voice or the terms of a part of your
content, such as a brand or a product. All other members are free, reviewers included.

- The seat **comes from the permission**. A member is a custodian when their role has
  `manage_voice` or `manage_terms` and is limited to a part of the content.
- A person takes **one seat**, also with several parts or in several projects.
- Bowrain **rejects a grant** that would make more custodians than your plan includes,
  or on Team more than the [seats you pay for](#per-seat-pricing-on-team). The message
  has both numbers. The same applies when you edit a role so that it makes custodians, or
  restore an archived project that has some. On Team it also applies to an owner with such
  a role who becomes a member.
- When a plan includes no custodian seats, as after a lapsed trial, existing
  custodian grants are suspended. The voice profile, terms and rules stay as
  they are, and the grants return with the next plan that has seats. Each request that
  uses a suspended grant, from the web app or from an agent through the server's MCP
  endpoint, adds an `authz.denied` entry with the effect `suspend` to the audit log.
- The workspace **owner is always a custodian, without a billed seat**, so approval
  is always possible, even on Free.
- A part of your content that nobody looks after is marked on its card under
  [Where it applies](/server/context#profiles). Builds and runs continue there.

See [Members and roles](/server/members-and-roles#custodians-and-points) for how to
give someone a part of the content.

## What you pay on Team {#per-seat-pricing-on-team}

On the Team plan you pay for each custodian, per month. Members who are not
custodians are free, and so is the owner. The whole workspace shares the monthly
credits.

At checkout you pay for the custodians the workspace has at that time, and for at
least one. Team includes up to five custodians. Larger teams use the Enterprise
plan.

To add a custodian later, first add a seat:

1. Open the workspace settings and choose **Billing**. You need to be the owner.
2. Choose **Manage Subscription** and raise the quantity of your subscription, up to
   five. You pay the difference for the rest of the month at once.
3. Give the person the role for their part of the content.

When you reduce the seats, the lower price starts at the end of the period you paid
for. The custodians you have keep their permissions. Bowrain rejects the next new one
until the seats cover all of them.

## AI credits {#ai-credits}

One credit is one AI token. Both the tokens sent to the model and the tokens it returns
count.

### What uses credits {#what-consumes-credits}

| Uses credits | When it starts |
| --- | --- |
| Drafting translations in a run | By itself after a push, an uploaded file or new content from a connected site, unless the project [waits](/server/staying-up-to-date#draft-at-once-or-wait). Also when somebody starts a run |
| Reading new content for terms, and proposing them in your languages | By itself, after a push or when a language is added. Also when somebody starts it |
| A [context scan](/server/context-scan#credits-and-quota) | When somebody starts one. A scan for terms also starts by itself after a push, for a new project or when its content has grown |
| **Suggest a rewrite** in the [phone app](/server/review-on-your-phone#fix-a-translation) | When somebody taps it |
| An AI step in a flow that an [automation](/server/automation) runs | With the automation |

Editing, reviewing, checks, and reading content memory or terms use no credits.

**Billing** lists each use, with its date and the credits left.

### Which credits are used first {#top-up-packs}

| Order | Credits | When they end |
| --- | --- | --- |
| 1 | The monthly allowance of a paid plan | On the 1st of each month at 00:00 UTC, when the new allowance starts. Unused credits expire |
| 2 | The 200K trial credits each new workspace gets once | They do not end, and they do not renew |
| 3 | Credit packs: 200K credits for $5, a one-time purchase | They do not end |

To buy a pack, the owner selects **Buy credits**. Bowrain never buys one by itself.

### Use your own AI key {#bring-your-own-ai-key}

On any plan, you can add the key of your own AI provider in **Settings**, under
**Connections**. Work that runs on your own key uses no Bowrain credits, and you pay the
provider directly. If you saved several providers, Bowrain uses the one you added or changed
last.

| Work | With your own key |
| --- | --- |
| Drafting, also when somebody asks for a new draft of one text | Runs on your key and uses no credits |
| Reading new content for terms, and proposing them in your languages | Runs on your key and uses no credits. It also runs when the workspace has no credits left |
| The scan for terms that starts by itself after a push, or again from **Review plan** | Runs on your key and uses no credits. It also runs when the workspace has no credits left |
| A context scan that somebody starts, and **Suggest a rewrite** in the phone app | Run on Bowrain's AI and use credits |
| An AI step in a flow that an automation runs | Runs on Bowrain's AI and uses credits, unless the step sets a provider of its own |

If your provider rejects the key, or its quota is used up, the work stops. It never
continues on Bowrain's AI. An owner or admin corrects the key under **Connections**.
Bowrain also stops, with the reason, when it still cannot read the provider you saved after
several attempts.

Term work also needs a model that returns structured answers (JSON). When the scan for terms
or the proposing of terms stops, **Review plan** shows the reason. It starts again with the
next push.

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
| Change the plan, for a higher price | Select the plan, and confirm | At once. You pay the difference for the rest of the month |
| Change the plan, for a lower price | Select the plan, and confirm | At the end of the period you paid for |
| Change the card | **Manage Subscription** | At once |
| Cancel | **Manage Subscription** | At the end of the period you paid for |

A workspace has one subscription, and each change applies to it. To change it while a
payment is open, or while a cancellation or an earlier change waits for its date, first
complete or undo that in **Manage Subscription**.

Your invoices are in **Manage Subscription**.

### If a payment fails {#if-a-payment-fails}

The subscription is marked **past due**, and the owner gets an email. Update the card in
**Manage Subscription** to stay on the plan. If the subscription is canceled, by you or by
Stripe after repeated failed payments, the workspace moves to Free.

## Related {#related}

- [Members and roles](/server/members-and-roles#custodians-and-points): make somebody a
  custodian
- [How content stays up to date](/server/staying-up-to-date): choose when Bowrain drafts
- [Why drafting waits](/server/runs#held-work)
