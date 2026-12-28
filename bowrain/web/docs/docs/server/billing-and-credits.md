---
title: Billing and credits
description: What each plan includes, what uses AI credits, what happens when they run out, and how to change your plan.
sidebar_position: 13
keywords: [billing, plan, price, credits, trial, editor seats, markets, brands, credit pack, top-up, invoice, payment, bowrain]
---

# Billing and credits

This page is for the owner of a workspace, who manages the plan in **Settings**, under
**Billing**.

<!--
Plan facts come from bowrain/billing/plans.go (PlanLimits, MonthlyAllowance,
FreeTrialGrantCredits, FreeProjectAbuseCap, CreditPackCredits, PlanFeatures, DefaultTrialDays). The
landing renders the same facts from the generated
bowrain/web/landing/src/generated/plans.json. When plans.go changes, update
this page in the same change.
-->

## Plans {#plans}

| | **Free** | **Team** | **Enterprise** |
| --- | --- | --- | --- |
| Price | $0 | $20 a month for each editor, plus VAT | Custom |
| Monthly AI credits | none (200K trial credits, once for each account) | 3M for each editor | Unlimited |
| Editors | the owner | one for each seat you pay for | Unlimited |
| All other members | free | free | free |
| Markets | 2 | 25 | Unlimited |
| Brands | 1 | 3 | Unlimited |
| Projects | 3 | Unlimited | Unlimited |
| Git connectors | no | Yes | Yes |
| Custom connectors | no | Yes | Yes |
| API access | Yes | Yes | Yes |
| SSO / SAML | no | no | Yes |
| Bring your own AI key | Yes | Yes | Yes |

Free is free forever. The owner subscribes to Team in the app. Enterprise is arranged
directly and adds dedicated support, custom agreements and SLA terms.

Three things are never metered, on any plan:

- **Members who are not editors.** Viewers, translators, reviewers and developers are free
  and uncapped, and so are machine tokens.
- **Checks.** Every check runs without limit.
- **Where rules apply.** You can write different rules for as many products, channels and
  kinds of page as you need.

### Markets and brands {#markets-and-brands}

A **market** is a name for a [group of languages](/server/terminology#markets). A **brand**
has products, and a product has channels.

### Projects {#projects}

A workspace on Free has up to 3 projects. Archived projects do not count. Team, the trial and
Enterprise have no limit.

A workspace that moves to Free with more projects keeps all of them. You can create another
one when it has fewer than 3, or when it is back on Team.

### Editors {#editors}

<a id="custodians"></a>

An **editor** is a person who may change the voice or the terms, for all of your content or
for a part of it. The permissions are `manage_voice` and `manage_terms`, and one of them is
enough.

| Editors | Free members |
| --- | --- |
| The owner | Viewers and members of the workspace |
| Workspace admins | Observers, translators, reviewers and developers in a project |
| Project admins, and people with the role **Editor** in a project | |
| Everybody with a [role of your own](/server/permissions) that has one of the permissions | |

An editor takes one seat, also with roles in several projects. **Billing** lists the
editors by name, each with the role that makes them one.

**On Team**, a workspace has as many editors as seats. Bowrain rejects a role that would
make one more, and the message has both numbers. This also applies when you accept an
invitation, change what a role gives, give a role to a team, or restore an archived
project.

**On Free**, only the owner is an editor. You cannot make somebody an admin or a project
admin there. Give them the role **Member** in the workspace or **Developer** in a project, or
subscribe to Team. You can [hand the workspace over](/server/members-and-roles#hand-over) to
another member without a paid plan.

When you create a project and there is no seat for you, you get the role **Developer** in it.

**When a workspace moves from Team to Free**, the roles of all people stay as they are, but
only the owner can change the voice and the terms. The other editors can do so again when the
workspace is back on Team. A change that Bowrain rejects for this reason adds an
`authz.denied` entry with the effect `suspend` to the audit log.

See [Members and roles](/server/members-and-roles#editors) for how to give somebody a part
of the content.

## What you pay on Team {#per-seat-pricing-on-team}

You pay $20 a month for each editor, and for at least one. The owner is the first. Each seat
adds 3M AI credits a month, and the whole workspace shares them.

To add an editor, first add a seat:

1. Open the workspace settings and choose **Billing**. You need to be the owner.
2. Raise **Editor seats**. The page shows what you pay today and each month, and the credits
   you get.
3. Select **Change and pay**.
4. Give the person the role.

You pay for the new seat for the rest of the month you have paid for, and its credits are
added at once for the same time. For example, with 15 of 30 days left, a seat costs $10 plus
VAT and adds 1.5M credits.

When you reduce the seats, the lower price starts at the end of the month you have paid
for. Each editor takes a seat, so you cannot go below the number of editors. To reduce the
seats further, first change the role of an editor in **People**. The planned number of
seats also counts for new editors. To add another one before the change starts, select
**Undo change**.

## AI credits {#ai-credits}

One credit is one AI token. Both the tokens sent to the model and the tokens it returns
count.

### What uses credits {#what-consumes-credits}

| Uses credits | When it starts |
| --- | --- |
| Drafting translations in a run | By itself after a push, an uploaded file or new content from a connected site, unless the project [waits](/server/staying-up-to-date#draft-at-once-or-wait). Also when somebody starts a run |
| Reading new content for terms, and proposing them in your languages | By itself, after a push or when a language is added. Also when somebody starts it. The first import of a repository, and a sync that changes many files, [wait until somebody starts it](/server/connectors/github#names-and-terms) |
| A [context scan](/server/context-scan#credits-and-quota) | When somebody starts one. A scan for terms also starts by itself after a push, for a new project or when its content has grown |
| **Suggest a rewrite** in the [phone app](/server/review-on-your-phone#fix-a-translation) | When somebody taps it |
| An AI step in a flow that an [automation](/server/automation) runs | With the automation |

Editing, reviewing, checks, and reading content memory or terms use no credits.

**Billing** lists each use, with its date and the credits left.

### Which credits are used first {#top-up-packs}

| Order | Credits | When they end |
| --- | --- | --- |
| 1 | The monthly allowance of a paid plan, and the credits of seats you add during the month | On the 1st of each month at 00:00 UTC, when the new allowance starts. Unused credits expire |
| 2 | The 200K trial credits of your account, in the first workspace that you create | They do not expire, and they do not renew |
| 3 | Credit packs: 500K credits for $5 plus VAT, a one-time purchase | They do not expire |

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
| Free, or the trial | Buy a pack, subscribe to Team, or add your own AI key |
| Team | Wait for the 1st of the month, buy a pack, add a seat, or add your own AI key |
| Enterprise | Credits are unlimited, so AI work never pauses |

The owner of a paid workspace also gets an email when 80% of the monthly allowance is used.

## The trial {#trials}

The first workspace of your account starts with 14 days of Team, without a card. It has the
markets, the brands and the connectors of Team, and as many editors as you like. Its AI work
uses the 200K trial credits. The monthly credits of Team start with a paid subscription.

Each account has one trial, and gets the trial credits once. The workspace that you get when
you sign up has both. Every workspace that you create later starts on Free, without credits.
This is also so when you delete the first one. For AI work in such a workspace, add your own
AI key, buy a credit pack, or subscribe to Team.

If you only accept an invitation, your trial and your credits stay for the first workspace
that you create.

You are not charged when the trial ends. The workspace moves to Free and keeps its remaining
trial credits, voice profiles, terms, rules and roles. Only the owner can then change the
voice and the terms. You can subscribe before or after the trial ends.

## Change or cancel your plan {#managing-your-subscription}

Only the owner can do this, in the web app. In the desktop app, select **Change in the
browser**.

| To | Under **Billing** | It takes effect |
| --- | --- | --- |
| Subscribe | Choose the seats, and pay | When the payment is complete |
| Add editor seats | Raise **Editor seats**, and confirm | When the payment is complete |
| Reduce the seats | Lower **Editor seats**, and confirm | At the end of the month you have paid for |
| Undo a change that has not started | **Undo change** | At once |
| Change the card | **Change card**, and enter the new one | At once. The old card stays until you complete the form |
| Cancel | **Cancel plan** | At the end of the month you have paid for |
| Stay on Team after you cancelled it | **Keep Team** | At once |

Before you confirm a change, the page shows the amount to pay today, the new monthly
amount and the day the change starts. If your bank needs a confirmation, its window opens
above the page.

A workspace has one subscription, and each change applies to it. While a payment is open,
or while a cancellation or a change waits for its date, complete or undo that first.

### Who you buy from {#seller}

You buy from Link, a company of Stripe, which sells Bowrain's plans and credits. The payment
form in the app is from Stripe. You enter your address, your VAT number if you have one, and
the card in it, and they go from your browser to Stripe.

- The receipt comes from Link, with the name **Sold through Link**.
- The row on your card statement starts with `LINK.COM*`.
- You find your purchases at [link.com](https://link.com).

On a server without this form, the page opens Stripe's own pages for these steps.

### VAT {#vat}

The prices on this page and in the app are without VAT. Link adds the VAT where it applies.
It depends on your address and your VAT number. The payment form shows the total before you
pay. Bowrain shows prices in US dollars. Stripe's form can show the price in your currency.

When you add a seat, the amount to pay today and the next payment under **Billing** have the
VAT in them.

**Invoices** lists the newest invoices, each with its date, its total and its status. **Open**
shows the page of the invoice, where you can also download it.

### If a payment fails {#if-a-payment-fails}

The subscription is marked **past due**, and the owner gets an email. **Billing** shows the
amount. Select **Pay** to try the card again, or **Use another card**, which pays the amount
at once. If the subscription is canceled, by you or by Stripe after repeated failed payments,
the workspace moves to Free.

## Related {#related}

- [Members and roles](/server/members-and-roles#editors): make somebody an editor
- [How content stays up to date](/server/staying-up-to-date): choose when Bowrain drafts
- [Why drafting waits](/server/runs#held-work)
