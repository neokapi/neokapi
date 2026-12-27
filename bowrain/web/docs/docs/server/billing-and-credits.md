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

The prices are without [VAT](#vat).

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
2. Raise **Custodian seats**, up to five. The page shows the amount for the rest of the
   period you paid for.
3. Select **Change and pay**.
4. Give the person the role for their part of the content.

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
| A [context scan](/server/context-scan#credits-and-quota) | When somebody starts one |
| **Suggest a rewrite** in the [phone app](/server/review-on-your-phone#fix-a-translation) | When somebody taps it |
| An AI step in a flow that an [automation](/server/automation) runs | With the automation |

Editing, reviewing, checks, and reading content memory or terms use no credits.

**Billing** lists each use, with its date and the credits left.

### Which credits are used first {#top-up-packs}

| Order | Credits | When they end |
| --- | --- | --- |
| 1 | The monthly allowance of a paid plan | On the 1st of each month at 00:00 UTC, when the new allowance starts. Unused credits expire |
| 2 | The 200K trial credits each new workspace gets once | They do not expire, and they do not renew |
| 3 | Credit packs: 200K credits for $5, a one-time purchase | They do not expire |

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

Only the owner can do this, in the web app. In the desktop app, select **Change in the
browser**.

| To | Under **Billing** | It takes effect |
| --- | --- | --- |
| Subscribe | Select the plan, and pay | When the payment is complete |
| Move from Pro to Team | Select **Team** and the seats, and confirm | When the payment is complete. The unused part of Pro lowers the price |
| Add custodian seats | Raise **Custodian seats**, and confirm | When the payment is complete |
| Move from Team to Pro, or reduce the seats | Select the plan or the seats, and confirm | At the end of the period you paid for |
| Undo a change that has not started | **Undo change** | At once |
| Change the card | **Change card** | At once |
| Change the company, its address or tax number | **Edit**, beside **Billing details** | On the next invoice |
| Cancel | **Cancel plan** | At the end of the period you paid for |
| Stay on the plan after you cancelled it | **Keep Pro** or **Keep Team** | At once |

Before you confirm a change, the page shows the amount to pay today, the new monthly
amount and the day the change starts. If your bank needs a confirmation, its window opens
above the page.

A workspace has one subscription, and each change applies to it. While a payment is open,
or while a cancellation or a change waits for its date, complete or undo that first.

You enter the card in a form of Stripe, and its number goes from your browser to Stripe.
Bowrain shows only the type of the card, its last four digits and the month it expires.
On a server without this form, the page opens Stripe's own pages for these steps.

**Invoices** lists the newest invoices, each with its date, amount, status and PDF.

### VAT {#vat}

The prices on this page and in the app are without VAT. For customers in Norway, VAT is added
to each payment. Customers in other countries pay no Norwegian VAT.

**Your company's details.** When you subscribe or buy a credit pack, the payment form has
fields for the address of your company, its name and its tax number. In Norway the tax number
is the organisation number followed by `MVA`. Later you change them under **Billing**: select
**Edit** beside **Billing details**. If the address is missing, the page shows **Add address**,
and you add it before you change the plan.

**Where you see the VAT.** Before you confirm a change, the page shows the amount, the VAT and
the total, for today and for each month. The next payment and the totals under **Invoices**
include VAT. The PDF of an invoice has the VAT on a row of its own, with your company's details.

### If a payment fails {#if-a-payment-fails}

The subscription is marked **past due**, and the owner gets an email. **Billing** shows the
amount. Select **Pay** to try the card again, or **Use another card** first. If the
subscription is canceled, by you or by
Stripe after repeated failed payments, the workspace moves to Free.

## Related {#related}

- [Members and roles](/server/members-and-roles#custodians-and-points): make somebody a
  custodian
- [How content stays up to date](/server/staying-up-to-date): choose when Bowrain drafts
- [Why drafting waits](/server/runs#held-work)
