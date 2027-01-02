---
title: Request authority, audit and accounting
description: Where to follow a workspace request, a deferred approval and the credit record in Bowrain.
---

# Request authority, audit and accounting

Architecture: [Workspace access and usage](/developer/architecture/workspace-access).

## Follow an approval {#approval}

Paths on this page start in `bowrain/`.

1. `core/auth` defines roles, permission bits, scopes and coordinate
   filters. `auth` contains the membership store and identity provider
   adapters. A coordinate filter can constrain only part of a point.
2. `principal/principal.go` combines membership, applicable denials and
   token scopes. An unreadable scope produces an error. `server/principal.go` attaches this result to the request.
3. `auth/review_authority.go` resolves authority for a worker receiving
   a pushed approval outside a request. Check the project and language
   of the change along with the membership. The block's editing access
   in `store/abac.go` and the status of its translation are independent.
4. `admission/admit.go` records the judgement on a context write.
   `server/admission_matrix_test.go` exercises the routes and their
   expected outcomes. Consult that matrix when adding a write path.

## Follow an audit event {#audit}

An audited writer using `auditoutbox` stages an event with an ID and
timestamp. The store inserts the intent into `audit_outbox` on the
transaction that commits the write. A rollback drops both. After commit
the [event bus](/developer/events) delivers the event. The consumer appends
the audit entry and clears the intent. `event.AuditOutboxRelay` picks up
intents still present after a grace period. Both paths use the same
chained insert keyed by event ID.

## Follow a model call {#accounting}

| Question | Implementation |
| --- | --- |
| Where are the plans? | In the list `plans` in `billing/plans.go`, from the lowest to the highest. An entry (`PlanSpec`) has the price, the monthly credits, the limits and the features. `go generate ./billing` in `bowrain/` writes them to the `plans.json` files of the website, the app and ctrl. To add a plan, add an entry, generate the files, write a text for the plan in `web/landing/src/components/Plans.tsx` and `packages/app/src/routes/pricing.tsx`, and run `cmd/stripe-provision` for each Stripe account before the deploy. |
| Where does the server find a price in Stripe? | `billing/prices.go` reads the active prices by their lookup keys (`Plan.LookupKey` and `CreditPackLookupKey`) and keeps them for 10 minutes. A price whose metadata `bowrain_plan` is of another plan is left out and logged, because the webhook reads the plan of a subscription from it. `cmd/stripe-provision` creates a product and a price for each plan. When the amount in `plans.go` is another one, it prints a warning, and with `-new-prices` it creates a price that takes over the lookup key. The subscriptions from before keep theirs. |
| How many people can join a workspace? | `MaxMembers` of the plan, or of the planned one when that is lower (`Subscription.MemberLimit` in `billing/memberlimit.go`). `roomFor` in `server/plan_members.go` compares it with the members when somebody is invited, is added or accepts an invitation. `fitsPlan` does so when an owner selects a plan. Both lead to a `409` with the code `member_limit`. |
| Is the feature enabled? | `billing/middleware.go` reads the workspace plan and feature overrides. `billing/webhooks.go` handles subscription events and can refresh the cached workspace plan. |
| Which subscription is the current one? | The `subscriptions` row has its Stripe id. `billing/purchase.go` opens Stripe's page for a purchase or a change, and `billing/webhooks.go` reads the subscription of an event from Stripe before it writes the row. Both run under `BillingStore.LockBilling`, one at a time for a workspace. |
| How does the owner change the plan? | `server/handlers_billing_change.go` has the routes under `/api/v1/:ws/billing`. `POST /preview` returns what a plan costs today and each month, and when it starts. `POST /change` takes the plan and the amount that the owner confirmed (`due_now`), and returns a `409` with `preview_outdated` when the change costs more by then. `ChangePlan` in `billing/change.go` updates the subscription for a higher plan with `pending_if_incomplete`, so the plan changes only with the payment. For a lower plan it creates a subscription schedule in Stripe, and `subscriptions.planned_plan` has the plan until it starts. `POST /cancel` ends the subscription with the paid period, `/keep` undoes that and a change that has not started, and `/pay` tries an open invoice again. `GET /account` returns the current state from `billing/account.go`. |
| How does the owner pay? | `billing/stripe.go` creates every Checkout Session in `createSession`, always with `managed_payments`: Stripe's Link is the merchant of record, adds the VAT and sends the receipt. `billing/payment.go` opens one with `ui_mode=embedded_page` for a plan or a credit pack, and `POST /payments/finish` applies a completed one. The app shows it on the page `/settings/billing/pay` (`routes/workspace/pay.tsx`), which has no menu. The request has the background color and the language of the page, and `billing/look.go` passes them to Stripe. It leaves out a value that Stripe does not accept, so that the form opens without it. The webhook applies the same session if the browser never returns, and each payment counts once. |
| How does the owner withdraw from a purchase? | `GET /purchases` under the same routes returns the purchases of the last 14 days with the amount that comes back, and `POST /withdraw` takes the id of one. Both are in `server/withdrawals.go`. The table `billing_purchases` has a row for each trial, first payment for a plan and credit pack, written together with its credits (`billing/purchases.go`). A higher plan gets a row of its own, which takes the place of the one before. `planParts` in `billing/withdrawal.go` follows the money that its invoice took over to the earlier payment, and refunds both. `Withdraw` in `billing/withdrawal.go` ends the subscription, and then refunds the payment, with an idempotency key for the purchase. When a step fails, the route returns `received`, and `startWithdrawals` completes it in a loop. The period ends on the next working day when its last day is on a weekend, and the server accepts a withdrawal for some days after that. |
| Where does each page get the days left of a trial? | `GET /api/v1/:ws/permissions` returns `plan_notice` to the owner, and to nobody else, with `trial_ends_at` during a trial or `payment_failed` after a payment that failed (`planNoticeOf` in `server/handlers_permissions.go`). The top bar shows it (`routes/plan-notice.tsx`). |
| Who gets the emails about a purchase and a withdrawal? | The owner gets one for each purchase, with the last day and the withdrawal form, and one for each withdrawal, with its time and the amount. `NotifyPurchases` in `billing/notifications.go` sends each one once. |
| Who gets the section in Norwegian? | A customer with a billing address in Norway, and a reader whose language is Norwegian, in the emails about a purchase, a withdrawal and a running subscription. `inNorwegian` in `server/billing_norwegian.go` has the rule, and the country comes from Stripe. It is a legal text with its own wording in `emails/src/norwegian.tsx`, and no translation changes it. `mailer/testdata/norwegian` has the expected text. |
| How does the card change? | The session for a new card has `mode=setup` and no merchant of record, because Stripe offers `managed_payments` only for payments. So it can have `ui_mode=elements`: `StripeCardForm.tsx` shows Stripe's fields in a dialog on Billing, with the colors, the radius and the font of the theme (`cardLook.ts`). Stripe charges the card of the subscription until it is detached from the customer, and rejects a change of that field. So `UseCard` in `billing/payment.go` first makes the new card the default of the customer, and then detaches the old one. |
| Which plan does a new workspace have? | None while payment is open. `startPlan` in `server/handlers_workspace.go` then calls `OfferTrial` in `billing/trialoffer.go`, which reserves the trial of the account for its first workspace in the table `account_trials` and gives the workspace the status `trial_offered`. The first event about its subscription calls `TakeTrialOffer`, which gives the one-time credits and ends the reservation. While payment is closed, `StartTrial` starts a trial without a card in every workspace, with the credits in the first one of an account. The account stays in `account_trials` when the workspace is deleted. Every other workspace gets a trial allocation of 0 credits, because a workspace without any allocation has no limit. When the creation could not write this, `ensureStartPlan` does it with the next request. With `BOWRAIN_WORKSPACE_PLAN` there is no trial, every workspace gets the one-time credits, and `billing/workspaceplan.go` puts it on that plan. |
| When is a workspace read-only? | When payment is open and `workspaces.plan` is `free`, the value for no plan. `billing.WriteGate` in `billing/readonly.go` makes the check and returns the reason: `trial_offered`, `trial_ended`, `subscription_ended`, `payment_failed` or `no_subscription`. |
| Where is the check? | `WriteGateMiddleware` in `server/read_only.go` covers the REST routes, and `gateCall` the agent tools and the gRPC methods. The lists of the exceptions are in the same file, each entry with its reason. `TestReadOnly_EveryRoute` sends a request to every route, and compares all tables before and after the `GET` requests. The workers check again before a model call and before the outbox of a push starts work. |
| What does a client receive? | `403` with the code `workspace_read_only` in `code`, the `reason`, and the sentence in both `message` and `error` (`apierror.WriteSentence`). kapi reads it as a `client.WorkspaceReadOnlyError` and prints the sentence. |
| What does the work of accepted content do? | It is held with the reason `read_only`. A subscription releases it, as new credits release work that is held for credits (`server/convergence_holds.go`). |
| How is payment opened? | With `PUT /api/admin/payment` in `server/handlers_payment_switch.go`, a switch on the Platform page of the control plane. It is rejected without a Stripe key, a webhook secret and an active price for each plan that is for sale, and on a server with `BOWRAIN_WORKSPACE_PLAN`. A test key opens it only on a development server (`BOWRAIN_ALLOW_INSECURE_DEV`). `OpenPayment` in `billing/opening.go` writes the setting `billing.payment_open`, its date and the ends of the trials in one transaction. |
| How is payment tested on a server that takes real payments? | With `PUT /api/admin/workspaces/:id/stripe-sandbox` in `server/handlers_stripe_sandbox.go`, which only an administrator can call. `SetSandbox` in `billing/sandbox.go` writes `subscriptions.stripe_sandbox`. `accountFor` in `server/stripe_account.go` returns the Stripe client and the publishable key for a workspace, and `paymentOpenFor` returns true for one in the sandbox. The events of the sandbox come to `/api/webhooks/stripe/sandbox` with a secret of their own, and each webhook handler ignores the workspaces of the other account. |
| When does a trial end? | Stripe ends a trial with a card, with the first payment or with a cancellation. For the others, `ExpireTrials` in `billing/postgres.go` sets the plan to `free` after `trial_ends_at`, and returns nothing while payment is closed. `billing.TrialSweeper` calls it from the worker when it starts and then at an interval. While payment is closed, `OpenTrials` puts a workspace whose plan is `free` into a trial. |
| Who gets the email before the end of a trial? | The owner. Link sends it for a trial with a card. Bowrain sends it for the others, once for each end. `billing.TrialReminder` runs once an hour in the server, which has the mail settings (`billing.EmailLoop`). `ClaimEndingTrials` in `billing/trialreminder.go` returns the trials that end within `TrialReminderTime` and writes them to the table `billing_notices` in the same statement, so one of several servers sends the email. A trial whose email was not sent is taken out of the table and tried again. |
| Who gets the emails about credits and payments? | `billing.BillingNotifier` sends each one once for its occasion, with the same table. The owner gets one when most of the monthly credits are used, and one when none are left, each once for a paid period, or once a month without one. Credits that the server spends lead to the email at once (`UsageHooks`). For the credits that the worker spends, `billing.CreditReminder` in the same hourly loop reads the workspaces with one query (`CreditEmailsDue`) and applies the same rule. The address on the invoice gets one for each invoice whose payment failed, and one when the payment needs a confirmation at the bank. Stripe sends `invoice.payment_action_required` and `invoice.payment_failed` for the second case, so `applyUnpaidInvoice` in `billing/webhooks.go` reads the state of the payment from Stripe and sends one email. The same loop sends the owner the email that a paid subscription is running: five months after its first payment, and every five months after that (`RunningSubscriptions` in `billing/runningreminder.go`). `server/billing_emails.go` writes them, and sends none without `BOWRAIN_APP_PUBLIC_URL`. |
| How does a workspace change its owner in one step? | `POST /api/v1/:ws/members/:uid/hand-over` in `server/hand_over.go`, which also works in a read-only workspace. `HandOver` in `auth/postgres.go` writes both workspace roles, the project roles of the former owner and the audit entry `member.owner_changed` in one transaction. |
| When are the monthly credits added? | On a plan with a subscription, with each payment. `invoice.paid` leads to `GrantPaidCredits` in `billing/paidcredits.go`, which reads the invoice again from Stripe and adds a row to `credit_allocations` for the period of its line. A discount of 100% leaves the amounts of the lines as they are, so that customer gets the credits. The row counts while its subscription is the one of the workspace, so the order of the events does not matter, and a second delivery adds nothing. A plan that an operator sets, such as Enterprise, has no payment in Stripe. Its credits come with the first use in a calendar month (`EnsureMonthlyAllocation`). A trial and a workspace without a plan get none. |
| Which key is used? | `jobs/resolved_provider.go` separates the provider from its source. The workspace resolver takes the durable workspace ID and saved configuration ID. |
| Does the call count? | `ResolvedProvider.Metered` delegates to the provider classification. Metered jobs use `jobs/quota.go`. `jobs/quota_reserve.go` can reserve capacity per translation chunk. |
| Which balance changes? | Platform-key calls use `billing.UsageHooks` for credits. A metered workspace-key call counts toward the monthly usage limit. A platform-key call counts toward it too, except in a workspace whose credits limit it (`LimitedByCredits` in `billing/triallimit.go`): a trial, Pro and Team. A limit in `ai_quotas` counts every call. `billing/hooks.go` derives the external meter event's idempotency key from a reference for the work. |
| How do several jobs share the last credits? | `UsageHooks.ReserveTokens` in `billing/reservation.go` writes a row to `credit_reservations` for the next part of a job, under a lock for the workspace, and only while the balance is above what is reserved. The amount comes from the length of the text, and is at least what the last part of the job used. The job charges the part and then deletes the row. Another job waits while all credits are reserved, and gets `ErrNeedsCredits` when none are left. The worker renews the row while the part runs, so the row of a worker that stopped ends after a minute. The next run of the job replaces it at once. |
| How do large pieces of work use the last credits? | `UsageHooks.ReserveWork` in `billing/reservation.go` reserves the estimate for a flow over one file and language (`AIRun.StartPart` in `service/flow_metering.go`), and for the direct translation of a file. It returns `TooFewCreditsError` when the estimate goes more than `MaxPastBalance` past the balance, and `ErrCreditsInUse` when other work has reserved what is missing. The provider of the run makes no further call after `CreditReservation.MayUse` credits. |
| What happens to a file that is not read? | It stays in `extraction_jobs` with the status `held` and `waits_for = 'credits'`. `HeldExtractionReleaser` in `jobs/extraction_release.go` puts it back in the queue when the workspace has credits or a key of its own: the server at once after a change, and the worker on a timer. The next job reads only the blocks that are not read yet. `GET /drafting` returns the number of files as `reading_needs_credits`. |
| What limits a trial beside its credits? | `billing.TrialMonthlyTokens`, a number of tokens a month on the platform's AI. `CheckCredits` and `ReserveCredits` return at most what it leaves (`billing/triallimit.go`), and credits that were bought or granted are added to it. It is counted from the rows of `ai_usage` that credits pay for (`spends_credits`), so it also ends work whose credits are not charged because of a defect. Work on the workspace's own key and the platform's own model measurements are not marked. A workspace with a row in `ai_quotas` has that limit in its place. |
| What about flows? | `service/flow_metering.go` defines the accountant supplied to a flow run. A deployment without an accountant can run flows without platform metering. |

A reservation failure and an exhausted allowance have different outcomes.
If the reservation store returns an error, the chunk may proceed. Capacity
reserved by another running job can cause a wait. Insufficient remaining
quota can stop the chunk. See [Background
execution](/developer/architecture/execution) for the job lifecycle.

## Follow a change of address {#address}

`PATCH /api/v1/:ws` with a `slug` calls `ChangeAddress` in
`auth/slug_reservations.go`. The new slug, the reservation of the former one
and the check that nobody else has either are one transaction, so a request
that arrives at the same moment gets `409`.

No row moves. Some tables identify a workspace by a key, which is the first slug
it had: the terms and memory tables, `ai_quotas`, `ai_usage`, the email
choices, the digest and older activities. `workspaces.store_key` contains that
key from the first change on. `storekey.Of` turns a workspace ID into its
`storekey.Key`. The terms and memory stores open with nothing else, so a slug
cannot be passed by mistake. The other stores take the workspace ID and look the
key up themselves. The key stays on the server: responses, links and logs for
customers contain the slug and the ID.

A request at the former slug gets `404`. While the slug is reserved, a member of
the workspace and a token of it get the code `workspace_moved` with the present
slug in `address` (`noWorkspaceAt` in `server/middleware_auth.go`). Anybody else
gets the response for a slug that was never in use. kapi reads the code as a
`client.WorkspaceMovedError` and prints the new value of `server.url`.

A new workspace gets its ID as the key when its slug is the key of another one,
or when rows are left under it (`rowsUnderAddress` in
`server/workspace_address.go`), or when a workspace with that key is still being
deleted (`keyOfDeleted` in `auth/workspace_deletion.go`). Add a table that is
keyed this way to the query in `rowsUnderAddress`. Identify the workspace by ID in
every other new table.

## Follow a deletion {#deletion}

`DELETE /api/v1/:ws` in `server/workspace_deletion.go` needs the name of the
workspace in its body, and `GET /api/v1/:ws/deletion` returns what goes. The
handler holds the lock for billing and calls `DeleteWorkspace` in
`auth/workspace_deletion.go`. That deletes the row of the workspace, and with it the
members, invitations, roles and tokens, and writes a row to `workspace_deletions` in
the same transaction. The row has what the rest is found with: the store key, each
slug with the time in which the workspace had it, the projects and the customer in
Stripe.

`removal.Remover` in the worker takes one deletion at a time:

1. `collect` adds the projects and customers that still have rows to the deletion.
2. `EndCustomer` in `billing/end_customer.go` closes the open payment pages, ends the
   subscriptions and detaches the cards.
3. `TakeWorkspaceDown` in `delivery/revoke.go` deletes the publications.
4. `deleteFiles` deletes the files, except those that an existing workspace has too.
5. `deleteRows` empties the tables in batches, then deletes the projects, and the audit
   log last.

Each step finds only what is left. After a failure the next attempt waits, from a
minute up to an hour. After the first attempt that leaves nothing, the worker looks
again every hour for a day, because a job or an event that was on its way can still
write a row. Then `finished_at` is set, and the lists in the row are emptied. A webhook
of Stripe for a workspace in `workspace_deletions` changes nothing.

A row is found by the ID of the workspace, in a table with store keys by its key, or by its
project. A slug can be of another workspace before and after, so it counts only for a row
without an ID, and only for the time in which the workspace had it. An attempt stops without
deleting anything when the row in `workspace_deletions` has no ID or no key, or when an
existing workspace has one of them. A worker whose deletion was finished by another one
deletes nothing either (`LockWorkspaceDeletion`).

A new table needs an entry in `removal/tables.go`: in `tables` with the condition for the
rows of a workspace, or in `kept` with the reason why they stay. A table whose rows a
foreign key deletes needs none. `TestEveryTableIsAccountedFor` fails without it, and
`TestTablesOutsideTheMigrations` does so for a table that a store creates itself.

## Signing in on Bowrain's own page {#sign-in-page}

With Cognito and `BOWRAIN_SIGNIN_PAGE`, people sign up and sign in at `/signin`, with a code
by email or a passkey. The port is `EmailSignIn` in `auth/email_sign_in.go`, and
`auth/cognito_email_sign_in.go` implements it. A server without it redirects to the identity
provider.

The requests are under `/api/v1/auth/signin`. Each of them is for the pending sign-in of the
browser, and each `POST` needs the header `X-Bowrain-Csrf`.

| Request | What it does |
| --- | --- |
| `GET` | Returns the step, `email` or `code` |
| `POST /email` | Mails a code. A new address gets an account without a password |
| `POST /code` | Tries a code. Returns the next address, or another step |
| `POST /passkey/start`, `POST /passkey/finish` | Sign in with a passkey of the address |
| `GET /password` | Opens the identity provider's page |

**Three flows.** The web app, the desktop and phone app, and the terminal all lead to this
page. The app and the terminal put a `state` into its address. Each flow has one function that
finishes it, in `server/signin_finish.go`. The callbacks of the identity provider call the same
functions.

**The pending sign-in** is in the session store under `signin:`, for ten minutes. Its key is a
random ID from an HttpOnly cookie. Cognito's session is in it, encrypted, and never in a
response. A finished sign-in deletes it, and so does the sixth try of a code.

**The same answer for every address.** Cognito takes a different time for a new account and for
a known one. The server therefore asks for the code in the background and answers after a fixed
time. Every refused code gets `wrong_code`, and the server counts the time of a code itself.

**An account that somebody else prepared.** Anybody can sign an address up on Cognito's page
with a password of their own. Two rules keep that password out of an account in Bowrain:

- When a code opens a Cognito account with a password that no Bowrain account belongs to, the
  server deletes the Cognito account and creates it again without one. The person enters a
  second code.
- A sign-in with a password or a passkey that is new to Bowrain needs a code by email first.

**A passkey for a new account.** After the first sign-in on the web, the page
`/signin/passkey` offers one. It uses the access of that sign-in, which is stored for a few
minutes as [`elevtok:`](#changing-an-email-address).

`testutil/cognitotest` is an HTTP test double of a user pool. It checks the secret hash of each
request and the signature of each passkey.

## Changing an email address {#changing-an-email-address}

`server/email_change.go` has the change. `GET /api/v1/auth/me/email` returns whether the
server can make it (`available`), and the change that waits (`pending`).

1. `POST /api/v1/auth/me/email` checks the new address and returns the address of a fresh
   sign-in.
2. The callback of the sign-in compares the person and the time of the sign-in, and the
   email goes to the new address.
3. The person shows that the address is theirs. It changes at the identity provider first,
   then in Bowrain, and their other sessions end.

| Identity provider | What the email has | What makes the change |
| --- | --- | --- |
| Cognito, with `BOWRAIN_COGNITO_EMAIL_CHANGE` | A code, for `POST /api/v1/auth/me/email/code` | The access of the person |
| Keycloak with an admin client | A link, whose token goes to `POST /api/v1/auth/email/confirm` | The admin client |
| Any other | | The address cannot change in Bowrain |

Cognito takes the code only with the access that asked for it. The session store keeps that
access under a key of its own (`emailacc:`), encrypted, for 15 minutes at most. It is deleted
once the code was right or has expired. The access for passkeys (`elevtok:`) cannot be used
here, and this one cannot be used for passkeys.

After Cognito has accepted the code, the server reads the address there and stores that
one, when it is verified and no other account has it. Otherwise it stores nothing, and the
person signs in again, which stores the address.

The former address gets an email when Bowrain stores the new one (`tellFormerAddress`). That
email also goes out when the address changed at the identity provider, at the first sign-in
with the new address.

An API token gets a 403 for each of these requests.

A browser that has no session at the callback goes to `/account/session-ended`, which signs
the person in and returns to the page they started from. This holds for passkeys and for the
deletion of an account too.

## Deleting an account {#deleting-an-account}

`GET /api/v1/account/deletion` in `server/account_deletion.go` returns what goes.
`Fate` in `auth/account_deletion.go` is the one place that decides about a workspace:

| The person is | Fate |
| --- | --- |
| The only member | `deleted`, together with the account |
| The only owner, with other members | `blocks`, until it is handed over or deleted |
| A member, or one of several owners | `left` |

`POST /api/v1/account/deletion` takes the email address and the workspaces that the person
saw as deleted. It returns the address of a fresh sign-in, which is the
confirmation that passkeys use too. A list that has changed since gives a 409, and an API
token gives a 403.

The callback of the sign-in compares the person and the time of the sign-in, and deletes in
this order:

1. `EmptyAccount` closes the workspaces of fate `deleted`, deletes the memberships,
   invitations and API tokens, and writes a row to `account_deletions`, in one transaction.
   The session stays.
2. `SignInDeleter` deletes the sign-in at the identity provider.
3. `CloseAccount` deletes the row of the person, and with it their sessions. The row in
   `account_deletions` stays, so that no request creates the account again.

A step that fails leaves the person signed in, and they can try again. The access that the
fresh sign-in gives is used in step 2 and is not stored.

| Identity provider | How the sign-in is deleted |
| --- | --- |
| Cognito | With the access of the person (`aws.cognito.signin.user.admin`) |
| Keycloak with an admin client | With the admin client (`BOWRAIN_KEYCLOAK_ADMIN_*`) |
| Any other | It stays, and the page shows that (`sign_in_stays`) |

The worker then takes the name out of the rows that stay (`removal/people.go`). It looks
again every hour for a day, as it does for a workspace. A new column with a person in it
needs an entry there: `TestEveryColumnWithAPersonIsAccountedFor` fails without it.

The rows of the audit log stay as they are, because each one contains the hash of the one
before. `server/audit_places.go` leaves out the name, the email address, the IP address and
the browser of a former member when it returns them. A new row has no name of a person and
no email address in its data (`event.WithoutNames`).

A request with a token of a deleted account gets a 401 with the code `account_deleted`. The
phone app then removes what it has stored about the person.
