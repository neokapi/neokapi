---
title: Billing and credits
description: What each plan includes, what uses AI credits, what happens when they run out, and how to change or cancel the plan.
sidebar_position: 13
keywords: [billing, plan, price, credits, trial, read-only, workspace, markets, brands, credit pack, top-up, invoice, payment, bowrain]
---

import { BeforePayment } from "@site/src/components/BeforePayment";

# Billing and credits

This page is for the owner of a workspace, who manages the plan in **Settings**, under
**Billing**.

<BeforePayment>

:::note[Payment is not open yet]
You cannot subscribe or buy credits yet, and your trial does not end before you can. When
payment opens, each trial has at least 14 days from that day.
:::

</BeforePayment>

<!--
Plan facts come from bowrain/billing/plans.go (plans, FreeTrialGrantCredits,
CreditPackCredits, CreditPackPriceCents) and trial.go (DefaultTrialDays). The
landing renders the same facts from the generated
bowrain/web/landing/src/generated/plans.json. When plans.go changes, update
this page in the same change.
-->

## Plans {#plans}

| | **Pro** | **Team** | **Enterprise** |
| --- | --- | --- | --- |
| Price for a month, plus VAT | $9 | $49 | Custom |
| AI credits each month | 300K | 2M | Agreed with you |
| [Members](#members) | One person | Everyone, in any role | Everyone, in any role |
| Markets | 25 | 25 | Unlimited |
| Brands | 3 | 3 | Unlimited |
| Projects | Unlimited | Unlimited | Unlimited |
| Git connectors | Yes | Yes | Yes |
| Custom connectors | Yes | Yes | Yes |
| API access | Yes | Yes | Yes |
| SSO / SAML | No | No | Yes |
| Bring your own AI key | Yes | Yes | Yes |

The owner subscribes to Pro or Team in the app, and can [change the plan](#change-plan)
later. Enterprise is arranged directly and adds more AI credits, dedicated support, custom
agreements and SLA terms.

Three things are never metered, on any plan:

- **Roles and machine tokens.** Another role or token costs nothing.
- **Checks.** Every check runs without limit.
- **Where rules apply.** You can write different rules for as many products, channels and
  kinds of page as you need.

### Markets and brands {#markets-and-brands}

A **market** is a name for a [group of languages](/server/terminology#markets). A **brand**
has products, and a product has channels.

## What you pay {#price}

You pay for each workspace, and not for each person in it. Each monthly payment adds the AI
credits of the plan, shared by the workspace. They last until the next payment. If you need
more before that, buy a [credit pack](#top-up-packs).

### How many people can join {#members}

On Team and Enterprise, you invite as many people as you want. Pro is for one person: you can
subscribe to it when you are the only member. To invite somebody, [change to Team](#change-plan)
first.

## AI credits {#ai-credits}

One credit is one AI token. Both the tokens sent to the model and the tokens it returns
count.

Bowrain also sends the model your voice, your terms, and the two blocks before and after
the ones it translates, with their translations. So one changed block uses more credits
than its own length suggests. The other blocks are not translated again.

### What uses credits {#what-consumes-credits}

| Uses credits | When it starts |
| --- | --- |
| Drafting translations in a run | By itself after a push, an uploaded file or new content from a connected site, unless the project [waits](/server/staying-up-to-date#draft-at-once-or-wait). The [first import](/server/connectors/github#first-import) of a repository always waits until somebody starts it. Also when somebody starts a run |
| Reading new content for terms, and proposing them in your languages | By itself, after a push or when a language is added. Also when somebody starts it. The first import of a repository, and a sync that changes many files, [wait until somebody starts it](/server/connectors/github#names-and-terms) |
| A [context scan](/server/context-scan#credits-and-quota) | When somebody starts one. A scan for terms also starts by itself after a push, for a new project or when its content has grown |
| **Suggest a rewrite** in the [phone app](/server/review-on-your-phone#fix-a-translation) | When somebody taps it |
| An AI step in a flow that an [automation](/server/automation) runs | With the automation |

Editing, reviewing, checks, and reading content memory or terms use no credits.

Under **Billing**, **Show usage** lists each use, with its date and the credits left.

### Which credits are used first {#top-up-packs}

| Order | Credits | When they end |
| --- | --- | --- |
| 1 | The monthly credits of your plan | On Pro and Team with the next payment, which adds new ones. On Enterprise on the 1st of each month at 00:00 UTC. Unused credits expire |
| 2 | The 200K trial credits of your account, in the first workspace that you create | They do not expire, and they do not renew |
| 3 | Credit packs: 1M credits for $15 plus VAT, a one-time purchase | They do not expire |

**Billing** shows the day of the next credits. After you cancel the plan, it shows the last
day on which you can use the ones you have.

To buy a pack, the owner selects **Buy credits**. Bowrain never buys one by itself.

### Use your own AI key {#bring-your-own-ai-key}

On any plan, you can add the key of your own AI provider in **Settings**, under
**Connections**. Work that runs on your own key uses no Bowrain credits, and you pay the
provider directly. If you saved several providers, Bowrain uses the one you added or changed
last.

| Work | With your own key |
| --- | --- |
| Drafting, also when somebody asks for a new draft of one block | Runs on your key and uses no credits |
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

AI work pauses, and the owner gets an email within about an hour. Everything else continues: editing, review,
checks and browsing.

Bowrain finishes the blocks it is working on, which can use slightly more credits than you
have left. It keeps everything that is drafted or read by then. **Home** shows what
waits: the drafting, and the files that are not yet read for names and terms. Both continue
by themselves when there are credits again.

A flow that a rule runs works on one file and language at a time. When the next one needs
far more credits than you have left, the flow stops before it. The log of the run shows how
many credits it needs. The files that are finished are kept. The flow does not start again
by itself when you add credits. The rule starts it the next time, for the files of that push.

| Your plan | How AI work starts again |
| --- | --- |
| The trial | Buy a pack, subscribe, or add your own AI key |
| Pro | Wait for the next payment, [change to Team](#change-plan), buy a pack, or add your own AI key |
| Team | Wait for the next payment, buy a pack, or add your own AI key |
| Enterprise | Wait for the 1st of the month, ask us for more credits, or add your own AI key |

The owner of a paid workspace also gets an email when 80% of the monthly credits are used.

## The trial {#trials}

Your first workspace has a trial: 14 days of Pro or Team, with 200K AI credits on either. It
has the limits and the connectors of that plan.

<BeforePayment>

While payment is not open, the trial is one of Team. It starts with the workspace, needs no
card and has no end. A further workspace is in such a trial too, without credits. For AI
work there, add your own AI key. The rest of this section is for the time when payment is
open.

</BeforePayment>

| In the trial | What happens |
| --- | --- |
| Start | You select **Start your trial** on **Home** or under **Billing**, choose the plan, and enter a card. Until then, the workspace is read-only |
| Price | You pay nothing on that day |
| First payment | It is on the day the trial ends. **Billing** shows the day and the amount before you enter the card. Link sends you an email when the trial starts and one before the payment |
| AI credits | You have the 200K credits. The monthly credits of the plan start with the first payment |
| Days left | The owner sees them at the top of every page. Select them to open **Billing** |
| Cancel | You select **Cancel trial** under **Billing**. The trial goes on to its last day, and you pay nothing. **Keep Team**, or **Keep Pro**, undoes it. To end the trial at once, choose **Now** |

Each account has one trial, and gets the 200K credits once. If you only accept an
invitation, you need no trial, and it stays for the first workspace that you create. When
you delete a workspace whose trial has not started, the next one that you create can start
it.

The trial credits need a card, and each card gives them once in a year. A card that you use
through Link counts too. With a card that has started another trial, or with Cash App, you
still have the 14 days. The first credits then come with the first payment, and until that
day you can buy a credit pack or use your own AI key.

A further workspace has no trial and no credits. It needs a subscription before its first
change.

A workspace from before payment opened has a trial without a card. You are not charged when
the trial ends.

## A read-only workspace {#read-only}

A workspace is read-only before its trial starts, after a trial without a subscription, and
after its subscription has ended. You can still read, search, download and export
everything, and `kapi pull` works. Nothing is deleted.

| You can still | It starts when the owner starts the trial or subscribes |
| --- | --- |
| Read, search, download and export | Editing, translating and reviewing |
| Run `kapi pull` | `kapi push` and `kapi up`, which stop with the reason until then |
| Subscribe and pay | AI work, runs and automations |
| Hand the workspace over, leave it or delete it | Connectors |
| Remove people, invitations, tokens, connectors and stored AI keys | Inviting people, and accepting an invitation |
| Change your own settings | Changes to rules, terms, voice, roles and projects |

Work on content that Bowrain received before the end waits, and continues when the owner
subscribes. Changes in a connected system during the read-only time start no work, then or
later. After the owner has subscribed, push to the branch again, or select **Fetch now** on
the [connector](/server/connectors).

## Subscribe, change or cancel {#managing-your-subscription}

Only the owner can do this, in the web app. In the desktop app, select **Change in the
browser**.

| To | Under **Billing** | It takes effect |
| --- | --- | --- |
| Subscribe | **Continue to payment** | When the payment is complete |
| Change the plan | **Change plan** | It [depends on the plan](#change-plan) |
| Change the card | **Change card**, and enter the new one | At once. The old card stays until you complete the form |
| Cancel | **Cancel plan**, or **Cancel trial** | At the end of the month you have paid for, or of the trial. The workspace is then [read-only](#read-only) |
| Cancel with your money back | **Cancel plan**, then **Now** | At once, for 14 days after the purchase. This is a [withdrawal](#withdraw) |
| Stay on the plan after you cancelled it | **Keep Team**, or **Keep Pro** | At once |

When you [delete the workspace](/server/workspaces#deleting-a-workspace), the subscription
ends at once, and the rest of the month is not paid back.

Before you subscribe, the page shows the amount to pay today and each month. If your bank
needs a confirmation, its window opens above the page.

A workspace has one subscription. To subscribe again after you cancelled the plan, select
**Keep Team**, or **Keep Pro**, before its last day.

While the subscription runs, you get an email every five months with the price, the day of the
next payment and how to cancel.

### Change the plan {#change-plan}

Select **Change plan** under **Billing**. Before you confirm, you see when the other plan
starts, what you pay today and what you pay each month.

| You change | The plan starts | You pay | AI credits |
| --- | --- | --- | --- |
| From Pro to Team | When you have paid. A whole new month starts on that day | The price of Team, less the money for the rest of the month on Pro | The 2M credits of Team are there at once. They replace what is left of the monthly credits of Pro |
| From Team to Pro | At the end of the month you have paid for | The price of Pro, from that day | You keep the credits of Team until then |
| In the trial | At once | Nothing. The first payment stays on its day and has the price of the new plan | You keep the trial credits |

- Until Pro starts, **Keep Team** undoes the change.
- Before you change to Pro, [remove the other members](/server/members-and-roles#workspace-roles).
  From then on, nobody else can join.
- If you have cancelled the plan, undo that first. If a payment is open, pay it first.

### Withdraw from a purchase {#withdraw}

You can withdraw from a purchase for 14 days, without a reason, and get your money back. This
holds for the trial, the subscription and AI credits.

The credits of a purchase are there at once, so you ask for that start when you buy. The price
of the credits that you have used by the day of the withdrawal is taken off. When half of the
credits are used, you get back half of what you paid.

Only the owner can do this. Under **Billing**, the plan or the trial has the row
**Changed your mind?** with a button, and each purchase of credits has a button of its own.
After a payment, you see the amount that you get back and the last day beside it. The next step
also shows the used credits. Select **Confirm withdrawal** to complete it.

| You withdraw from | The button | What happens at once |
| --- | --- | --- |
| The trial | **Withdraw from contract**, in **Your plan** | The trial ends, and no payment follows. The workspace is [read-only](#read-only) |
| The subscription, also after a change to Team | **Withdraw from contract**, in **Your plan** | It ends with its credits. The workspace is read-only until you subscribe again |
| AI credits | **Withdraw from purchase**, in **AI credits** | What is left of the credits is removed. The plan stays as it is |

The 14 days start again with the first payment after a trial, and with a change from Pro to
Team. A monthly renewal and a change to Pro do not start them again.

After a change to Team, you withdraw from Team and do not return to Pro. You get back what
you paid for Team and the money for the rest of the month on Pro, less the price of the used
credits. If you bought Pro in the 14 days before the change, you get that payment back the
same way.

You get an email for each purchase, with the last day and a form that you can use instead of
the button. Another email confirms the withdrawal. The money goes back to the card or the
account that you paid with, which usually takes 5 to 10 working days.

### Who takes the payment {#seller}

You buy from us. Link, a company of Stripe, takes the payment for us as the merchant of record.

You pay on a page of its own in the app. One side shows what you buy, what you pay today and
what you pay later. When you select **Start right away**, the payment form of Stripe opens on
the other side. You enter your address, your VAT number if you have one, and the card in it,
and they go from your browser to Stripe. **Back to Billing** leads back without a payment.

- The receipt comes from Link, with the name **Sold through Link**.
- The row on your card statement starts with `LINK.COM*`.
- You find your purchases at [link.com](https://link.com).
- When Link refunds a payment, the credits of that payment that you have not used are removed.

On a server without this form, the page opens Stripe's own pages for these steps.

### VAT {#vat}

The prices on this page and in the app are without VAT. Link adds the VAT where it applies.
It depends on your address and your VAT number. The payment form shows the total before you
pay. Bowrain shows prices in US dollars. Stripe's form can show the price in your currency.

The next payment under **Billing** has the VAT in it.

**Invoices** lists the newest invoices, each with its date, its total and its status. **Open**
shows the page of the invoice, where you can also download it.

### If a payment fails {#if-a-payment-fails}

The subscription is marked **past due**, and the owner gets an email. **Billing** shows the
amount. Select **Pay** to try the card again, or **Use another card**, which pays the amount
at once.

For some payments your bank needs a confirmation from you. The email and **Billing** then
show it. Select **Confirm the payment**, and confirm it in the window of your bank. Stripe
does not try such a payment again by itself.

In the meantime, the workspace keeps its plan, and you can use the credits you still have. New
credits come with the payment. If nobody pays or confirms the payment for about two weeks, the
subscription ends. The workspace is then [read-only](#read-only) until the owner subscribes
again.

## Related {#related}

- [Members and roles](/server/members-and-roles): invite people, and choose what each one can do
- [How content stays up to date](/server/staying-up-to-date): choose when Bowrain drafts
- [Why drafting waits](/server/runs#held-work)
