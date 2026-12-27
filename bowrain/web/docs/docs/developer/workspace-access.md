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
2. `principal/principal.go` combines membership, applicable denials,
   plan restrictions and token scopes. An unreadable scope produces an
   error. `server/principal.go` attaches this result to the request.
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
| Is the feature enabled? | `billing/middleware.go` reads the workspace plan and feature overrides. `billing/webhooks.go` handles subscription events and can refresh the cached workspace plan. |
| Which subscription is the current one? | The `subscriptions` row has its Stripe id. `billing/purchase.go` opens Stripe's page for a purchase or a change, and `billing/webhooks.go` reads the subscription of an event from Stripe before it writes the row. Both run under `BillingStore.LockBilling`, one at a time for a workspace. |
| How does the owner change the plan? | `server/handlers_billing_change.go` has the routes under `/api/v1/:ws/billing`. `POST /preview` returns the price of a change with its `proration_date`, and `POST /change` needs both back. `billing/change.go` applies an increase with `payment_behavior=pending_if_incomplete` and a decrease with a subscription schedule. `POST /cancel`, `/keep` and `/pay` undo or finish a change, and `GET /account` returns the current state from `billing/account.go`. |
| How is VAT added? | With `STRIPE_TAX`, `billing/tax.go` adds the settings of Stripe Tax to every session, subscription, schedule and preview. The amounts of VAT come from Stripe's previews. `PUT /details` saves the company, its address and its tax number with `billing/details.go`. A change without a usable address returns `409` with the code `address_needed`. |
| How does the owner pay? | `billing/payment.go` opens a Checkout Session with `ui_mode=form` for a plan, a credit pack or a card, and `POST /payments/finish` applies a completed one. The webhook applies the same session if the browser never returns, and each payment counts once. `billing/stripe.go` creates every session in `createSession`. |
| Which key is used? | `jobs/resolved_provider.go` separates the provider from its source. The workspace resolver takes the durable workspace ID and saved configuration ID. |
| Does the call count? | `ResolvedProvider.Metered` delegates to the provider classification. Metered jobs use `jobs/quota.go`. `jobs/quota_reserve.go` can reserve capacity per translation chunk. |
| Which balance changes? | Platform-key calls use `billing.UsageHooks` for credits. A metered workspace-key call still counts toward the usage limit. `billing/hooks.go` derives the external meter event's idempotency key from a reference for the work. |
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
`server/workspace_address.go`). Add a table that is keyed this way to that
query. Identify the workspace by ID in every other new table.
