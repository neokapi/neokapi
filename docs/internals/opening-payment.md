# The day payment opens in Bowrain

Payment opens with a switch on the **Platform** page of the control plane (ctrl), in the
card **Payment**. This checklist has the steps around the switch, with what to look at
after each one. The card links to it.

The switch changes the app. The website and the docs follow the constant
`SitePaymentOpen` in `bowrain/billing/plans_catalog.go`, because both are built before
anybody opens them.

| What | Follows | Changes when |
| --- | --- | --- |
| The app: **Billing**, the pricing page, the trials, read-only workspaces | The switch | You press **Open payment** |
| `https://bowrain.cloud/`, the pricing section | The constant | The change is on `main` |
| `https://bowrain.cloud/docs/`, the page [Billing and credits](../../bowrain/web/docs/docs/server/billing-and-credits.md) | The constant | The change is on `docs/stable` |

## Before the day

- [ ] **Get Stripe's approval.** Activate the Stripe account for live payments, and turn on
      Managed Payments there. Stripe has to approve the live account for it, and that can
      take days, so start with this step. Without the approval, Stripe rejects each payment
      form.
- [ ] **Put `bowrain-hq` on Enterprise.** In ctrl, open **Workspaces**, then the workspace,
      then **Change Plan**. With a trial it becomes read-only 14 days after the switch, and
      our own content stops there. Check that no other workspace of ours is without a plan.
- [ ] **Speak with the accountant.** The accountant knows how to book the sales, the
      payouts, the fees and the refunds. We are the seller. Stripe takes the payment for us
      as the merchant of record, and adds and pays the VAT, also for customers in Norway
      ([terms](https://stripe.com/legal/managed-payments),
      [countries](https://docs.stripe.com/payments/managed-payments/tax-compliance)).
- [ ] **Look at the real cost of the credits.** Compare what the AI provider charges for the
      monthly credits of each plan with its price, and for a credit pack with its price. Use
      a workspace of ours with real content, for translating and for finding terms. Do it
      again after the first ten customers.
- [ ] **Look at the phone app.** It has no price, and no button, link or sentence that leads
      to a purchase (Apple's App Store Review Guidelines, 3.1.1). Two tests check the
      texts: `bowrain/mobile/src/__tests__/serverError.test.ts` and
      `TestPurchaseCodes_ThePhoneAppHasThemAll` in `bowrain/apierror`. Look yourself at a
      read-only workspace, and at one without AI credits.
- [ ] **Prepare the infrastructure.** Open the pull request with `STRIPE_PUBLISHABLE_KEY` in
      the infrastructure repository. A merge to `main` applies there by itself, so leave it
      open until step 1.
- [ ] **Prepare the texts.** On a branch, set `SitePaymentOpen` to `true`. Run
      `go generate ./billing` in `bowrain/`, and commit the constant and the
      `plans.json` files. Open the pull request, and leave it open until step 4.
      Look at its preview: the pricing section and the docs page no longer have the
      sentence "Payment is not open yet".
- [ ] **Check that the docs can follow.** `docs/stable` needs
      `bowrain/web/docs/src/components/BeforePayment.tsx`. A release of Bowrain that
      has this file moves the branch to it.
- [ ] **Create the live objects** in the account:

      ```bash
      read -rs STRIPE_SECRET_KEY && export STRIPE_SECRET_KEY   # paste the live key
      go run ./bowrain/cmd/stripe-provision \
        -webhook-url https://app.bowrain.cloud/api/webhooks/stripe -env prod
      ```

      The command creates a product and a price for each plan and for the credit pack. It
      prints them, the webhook secret and the commands that store the two secrets. The server
      finds the prices by itself. The command also lists what to set by hand in the Stripe
      Dashboard. Do these steps, and run it again: the second run changes nothing. Then close
      the shell.
- [ ] **Run the command once more shortly before the day.** The webhook endpoint in Stripe
      has a list of events, and Bowrain can handle more of them after an update. The command
      adds the ones that are missing, and prints them. Examples are
      `invoice.payment_action_required`, for a payment that the buyer has to confirm at the
      bank, and `refund.created`, for a refund by Link.
- [ ] **Look at the refunds by Link.** Link can refund a payment without asking us, and does
      so by itself for some requests of customers. The setting for that is under
      <https://dashboard.stripe.com/settings/managed-payments>. The billing events of the
      workspace in ctrl show each one as `payment_refunded`.
- [ ] **Enter the terms of service and the privacy policy in Stripe.** The payment form links
      to both. Their addresses belong in the public details of the account,
      <https://dashboard.stripe.com/settings/public>.
- [ ] **Look at the terms on app.bowrain.cloud.** Sign in with an account that has not accepted
      them. The page **Accept the terms of service** comes before the workspace, and both links
      open the right text. The server sells nothing to somebody without an acceptance.
- [ ] **Practise it once.** Do step 3 on `app.bowrain.cloud` with a test card, as in
      [Test payment with the sandbox](#test-payment-with-the-sandbox). The switch itself
      (step 2) needs a development server (`BOWRAIN_ALLOW_INSECURE_DEV`) with a test key.
      Every other server rejects **Open payment** with a test key.
- [ ] **Choose the time.** A trial ends 14 days after the switch, so take a day whose
      14th day after it is a working day.

## Test payment with the sandbox

The production server can have the keys of a Stripe sandbox beside the live ones. Single
workspaces then pay with test cards, before and after payment opens, and all others stay in
the live account.

Set it up once:

- [ ] In the sandbox of the Stripe account, create the objects:

      ```bash
      read -rs STRIPE_SECRET_KEY && export STRIPE_SECRET_KEY   # paste the key of the sandbox
      go run ./bowrain/cmd/stripe-provision \
        -webhook-url https://app.bowrain.cloud/api/webhooks/stripe/sandbox -env prod
      ```

      An address that ends in `/sandbox` accepts only a test key. The command prints the
      settings with the names `STRIPE_SANDBOX_…`, and the commands that store the two secrets.
- [ ] Store them, and deploy the server and the worker again.

For each test:

- [ ] Create a new workspace. One that already pays in the live account cannot be used.
- [ ] In ctrl, open **Workspaces**, then the workspace, and press **Test payment**. The
      workspace has the mark **Stripe sandbox**, and its **Billing** page shows **Test mode**.
- [ ] Pay with the card `4242 4242 4242 4242`, any later date and any three digits.
- [ ] At the end, press **End payment test**, or delete the workspace. The test subscription
      ends in the sandbox.

Credits that are bought with a test card are real: the workspace can use them, and we pay the
AI provider. So only an administrator can start a test.

## 1. Give the server the live keys

- [ ] Store `STRIPE_SECRET_KEY` and `STRIPE_WEBHOOK_SECRET` with the commands from above.
- [ ] Merge the pull request with `STRIPE_PUBLISHABLE_KEY` in the infrastructure repository,
      and wait until it is applied. The owner then pays inside the app.
- [ ] Deploy the server and the worker again. A running task keeps the old values.

The keys alone sell nothing. Look at:

- [ ] ctrl, **Platform**, **Payment**: the card shows **Closed**, without a line "Not
      ready" and without the mark **Stripe test mode**. The button **Open payment** is on.
      When a plan has no price in Stripe, the line has its name: run `stripe-provision` again.
- [ ] The app, **Settings**, **Billing** of any workspace: it still shows that payment is
      not open.
- [ ] Stripe: the webhook endpoint is enabled.

## 2. Open payment

- [ ] In ctrl, press **Open payment**. The window shows how many workspaces have no
      subscription, and the days that each one gets. Confirm it.

Look at:

- [ ] The card shows **Open** and the time.
- [ ] A workspace in its trial: **Billing** shows an end of the trial 14 days from now or
      later, and the owner can subscribe.
- [ ] A workspace without a subscription, also an old one: it still accepts changes, and
      nobody sees the strip of a read-only workspace.
- [ ] The app's pricing page (`/pricing`): the sentence "Payment is not open yet" is gone,
      and the page states that the trial starts with a card.
- [ ] The log of the server has one line "payment was opened or closed", with your address.

## 3. Pay once yourself

Use a workspace of your own, without other members, and a real card.

- [ ] Subscribe to Pro, inside the app. The form shows the price of
      the pricing page plus the VAT.
- [ ] **Billing** shows Pro, the card, the invoice and the monthly credits.
- [ ] Select **Change plan**, and then Team. You see the price of Team less the money for the
      rest of the month on Pro. After you confirm, **Billing** shows Team, a whole new month
      and the credits of Team.
- [ ] Change back to Pro. **Billing** shows the day on which it starts. An invitation is
      rejected. Press **Keep Team**.
- [ ] Buy one credit pack. The credits are there after the payment.
- [ ] The receipts have come by email, from Link.
- [ ] In Stripe, each event of the webhook has the response 200.
- [ ] Cancel the plan. **Billing** shows the last day of the plan. Press **Keep Team**, and
      cancel again.
- [ ] The email about each purchase has come from Bowrain, with the last day for a
      withdrawal. With a billing address in Norway, it ends with the section "På norsk".
- [ ] Under **Billing**, select **Withdraw from purchase** for the credit pack, and then
      **Withdraw from contract** for the subscription. The dialog shows the price of the
      credits that you used. Stripe shows the rest of all three payments as refunded, the one
      for Pro too. The workspace is read-only, and the two confirmations have come by email.

When one of these fails, [close payment](#when-something-is-wrong) before you look for
the cause.

A refund in Stripe alone takes back the unused credits of its part of the payment, and does
not end the plan. When you refund a customer there, also end the subscription in Stripe. The
workspace is then read-only, and the credits of the plan end with it. A customer who withdraws by email can use the button instead,
which does all of this. When they cannot, do both steps in Stripe on the same day.

Then try the trial of a new customer, with an account that has no workspace yet:

- [ ] Sign up. **Home** shows **Start your trial** with 14 days, the day of the first payment
      and the price. The workspace is read-only.
- [ ] Start the trial with a real card. Stripe's button has the words "with obligation to
      pay", and the card is charged nothing. **Billing** shows the first payment with its day.
- [ ] The workspace accepts changes, and has 200K AI credits.
- [ ] The email about the start of the trial has come from Link.
- [ ] Select **Cancel trial**, so that no payment follows.

## 4. Publish the texts

- [ ] Merge the pull request with the constant. The push to `main` deploys the website
      (`deploy-landing.yml`).
- [ ] Put the same commit on `docs/stable` with `git cherry-pick -x`, and push the branch.
      The push deploys the docs. If `plans.json` conflicts, run the command from the
      preparation again on this branch. See
      [Documentation release channels](docs-release-channels.md).

Look at both in a private window:

- [ ] `https://bowrain.cloud/#pricing` no longer has the sentence "Payment is not open yet".
- [ ] `https://bowrain.cloud/docs/server/billing-and-credits` starts with the plans, without
      the note.

## 5. The days after

- [ ] Day 1: Stripe has no failed webhook event, and Sentry has no new error of the billing
      routes.
- [ ] Day 11: the owners of the trials get an email, three days before the end. Look at the
      one that comes to your own workspace. This is the email for a trial without a card. For
      a trial with a card, Link sends the owner an email at the start and one before the first
      payment. Bowrain adds none (decided on 29 December 2026).
- [ ] Day 14: the first trials end. A workspace without a subscription shows the strip with
      the reason, opens and exports everything, and rejects a change. Its owner can still
      subscribe, and the workspace accepts changes again at once.
- [ ] Five months after the first payment: each owner who pays gets the email "Your Team
      subscription is running", with the price, the next payment and how to cancel. The same
      email follows every five months. The law requires one at least every six months
      (digitalytelsesloven § 33). Without it, a consumer can cancel with no notice. Look at
      the one that comes to your own workspace. When it is not there, search the log of the
      server for "an email about billing was not sent".

## When something is wrong

Press **Close payment** in the same card. From that moment nobody can subscribe or buy
credits, read-only workspaces accept changes again, and the trials have no end.
Subscriptions stay as they are, and Stripe continues to charge them: refund or cancel them
in Stripe when you need to. The dates of the trials stay stored, so a second opening gives
nobody a shorter time.

If payment stays closed, set the constant back to `false` in the same two places as in
step 4.

## Change a plan or a price

The list `plans` in `bowrain/billing/plans.go` has every plan, from the lowest to the highest.
The server sells a plan only when Stripe has a price for it, so Stripe comes before the deploy.

1. On a branch, change the entry, or add one at its place in the order. Run
   `go generate ./billing` in `bowrain/`.
2. For a new plan, write its text on the two pricing pages:
   `bowrain/web/landing/src/components/Plans.tsx` and
   `bowrain/packages/app/src/routes/pricing.tsx`.
3. Update [Billing and credits](../../bowrain/web/docs/docs/server/billing-and-credits.md).
4. Run `stripe-provision` from the branch, with the key and the address of the sandbox, and
   then with those of the live account. The two commands are above. When you changed the
   amount of a plan or of the credit pack, add `-new-prices`. Without it, the command prints a
   warning and the price stays.
5. Merge the pull request soon after that. The running server sells for the new price within
   10 minutes, and the pricing pages show it only after the deploy.

Look at:

- [ ] ctrl, **Platform**, **Payment**: the card has no line "Not ready".
- [ ] **Billing** of a workspace in the sandbox shows the new plan or the new price.

Present customers keep their price, also after `-new-prices`. The credits and the limits of a
plan apply to them too: the limits with the deploy, and the credits with their next payment.
Keep the entry of a plan as long as a workspace has it.
