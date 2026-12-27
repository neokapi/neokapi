---
title: Troubleshooting
sidebar_position: 21
description: Fixes for the problems that come up in normal use, from sync conflicts and exhausted AI credits to connector failures, a desktop app that cannot reach its server, sign-in and automation logs.
---

# Troubleshooting

Each entry below is a problem that comes up in normal use, with what Bowrain
does and what you do next.

## On your phone {#on-your-phone}

| What you see | Why, and what to do |
| --- | --- |
| **A correction was not saved** | Somebody changed the text after you read it. **See your correction** shows both. **Save my version** writes yours over it, and **Keep the current text** leaves it. Your wording stays on the phone until you choose. |
| **A translation has no card** | It takes more than the phone shows: it was rejected, it fails a check, it is long, or the original changed after it was approved. Open [Review](/server/review) on a computer. |
| **You cannot approve a text you wrote** | Your workspace requires a second person. See [Members and roles](/server/members-and-roles#governance-controls). |
| **A change to a term is still waiting after you kept it** | A colleague's change to the same rule waits for review, so your answer is saved as a suggestion. |
| **The app is in the wrong language** | It follows the language of the phone. Change it in the phone's settings, under Bowrain. |

## On a document {#on-a-document}

| What you see | Why, and what to do |
| --- | --- |
| **Shown as plain layout** | Bowrain shows the text with its headings, lists and tables, and not the page's own design. That is how it shows a Markdown file, for example. |
| **Colours differ from your file** | A colour that is hard to read is shown lighter or darker. The background of a slide, the colour of empty cells, conditional formats and a web page's separate style sheet are not shown. In a translation, neither is the colour of single words. Your file keeps them all when you [download the translation](/server/documents#download-the-translation). |
| **No Edit on the original** | The text comes from a repository or a connected tool. Correct it there, and the next push or sync brings it to Bowrain. |
| **Nothing is checked here** | No voice is set for the document. [Set your words and voice](/quickstart#establishing-the-context). |
| **No translation is ready yet**, in the download | The file gets approved translations. Approve them first, or let the project [ship without review](/server/review-rules#ship-states). |
| **The text could not be read**, from a link | You may not see this project. Ask a project manager for [access](/server/members-and-roles#project-level-members). |
| **billing.md is no longer in the project**, from a link | The document, or the text the link points to, was removed after the link was copied. |

## Push and pull are out of sync {#push-and-pull-are-out-of-sync}

kapi keeps a project in step with the server the way git keeps a checkout in step
with a remote. It compares content by hash, so a push or pull transfers only what
actually changed.

Start with `kapi status`, which reports the delta between your local project and
the server: how many items have changed locally (to push) and how many have
changed on the server (to pull). Use `kapi diff` to inspect the specific changes
before you move them.

When both sides have changed, pull before you push:

1. `kapi status`: see what diverged.
2. `kapi pull`: bring the server's changes into your local project.
3. Review, then `kapi push`: send your local changes up.

The server versions every change, so a superseded value stays in history and
can be restored. To force a full transfer, for example after a local cache is
rebuilt, `kapi push --force` re-uploads every block and `kapi pull --force`
re-downloads everything, unchanged blocks included. Use these only when you
want to skip the content-hash comparison, because they do more work.

If a push stops because `kapi.yaml` was changed on the server, bring that change
into your file first. See
[When `kapi.yaml` changed on both sides](/connect/troubleshooting#when-kapi-yaml-changed-on-both-sides).

See [Commands](/connect/commands) for every option.

## AI operations are blocked ("out of credits") {#ai-operations-are-blocked-out-of-credits}

Hosted workspaces meter AI work in credits: paid plans have a monthly
allowance, and every workspace receives a one-time grant of trial credits at
creation. When the spendable balance is used up, only **AI operations** are
blocked. **Home** shows **AI drafting is paused**, and the remaining texts
[wait](/server/runs#held-work) until credits are available.
An AI action you start yourself, such as an AI quality check, fails with the
message that the credits are used up.
Everything that does not call an AI provider keeps working: browsing content,
editing by hand, running content memory lookups, pushing, and pulling.

You have three ways forward:

- **Wait for the monthly reset** (paid plans). Allowances reset on the 1st of
  each month at 00:00 UTC. The Free plan has no recurring allowance; its
  one-time trial credits do not renew.
- **Buy a credit pack.** Purchased credits never expire, and they are spent
  after the plan allowance and trial credits. Bowrain never buys a pack
  automatically.
- **Upgrade the plan** for a monthly allowance (or a larger one).

Two things are never metered against credits: a **bring-your-own AI key** (those
runs go to your own provider account), and a **self-hosted deployment** (which
runs without the billing pipeline and imposes no credit limit). See
[Security and privacy](/server/security-and-privacy#bring-your-own-ai-keys).

## AI could not draft some documents {#files-need-a-person}

When three drafts of a file in one language still leave texts open, the runs
stop drafting that file in that language, and the others go on. **AI could not
draft some documents** under **Needs you** on **Home** lists it. A change to the
file's source, or a translation a person writes, returns the file to the runs.

The cause can also be on the platform's side, such as a drafting fault that a
later release fixes. Once it is fixed, a member who manages the project
selects **Try again** beside it. The files go back to drafting and
a run starts. A file that a person has translated in since the drafts stopped
stays with that person. The action is recorded in the audit log and the
activity feed under the member's name.

With the API, send
`POST /api/v1/<workspace>/<project>/convergence/streams/<stream>/needs-person/try-again`.
The body may have a `locale` and `items`; an empty body covers every file and
language. The response lists the `reopened` and `kept` rows and the `run_id` of
the run that drafts them.

## Drafts fail the checks after a fix {#recheck}

A change to the terms, the voice or the decisions has the runs check every
translation it reaches again. A fault elsewhere, such as a drafting fault that
a later release fixes, leaves failing drafts that nothing checks again. A
member who manages the project selects **Check translations again** on
[the page of a run](/server/runs#a-runs-state). A run
starts and checks the stream's translations with no AI. Each failing
translation that a model wrote is drafted again. A failing translation that a
person wrote stays as it is, for a person to review, and so does a translation
that is the same text as its source. The action is recorded
in the audit log and the activity feed under the member's name.

With the API, send
`POST /api/v1/<workspace>/<project>/convergence/streams/<stream>/recheck`.
The body may have a `locale`; an empty body covers every target language. The
response has the `run_id` of the run that rechecks the stream.

## A connector sync failed {#a-connector-sync-failed}

A connector reports its standing through its status: the time of the last sync,
the count of items pending pull (changed upstream) and pending push (changed
locally), and a list of errors from the most recent attempt. When a sync fails,
the error text on the connector status is the first place to look; it usually
points at the upstream cause, such as an expired credential or an unreachable
source.

Bowrain does **not retry connector syncs automatically**. Fix the cause, for
example by refreshing a credential, correcting the configuration or restoring
access to the source, then start the sync again. Re-running a sync is safe:
like push and pull, it compares content and moves only what changed.

See [Connectors](/server/connectors).

## A translation is missing from the pull request {#a-translation-is-missing-from-the-pull-request}

Open the project's **Home** and look at **Delivery**. It shows the last delivery to
each repository and how many files were left out. The pull request gives the reason
for each file. The usual ones are a source file that isn't on the tracked branch,
and a source file whose text has changed since Bowrain last read it. A push
to the branch makes Bowrain read it again, and so does **Fetch now** on the
connector.

**The last delivery failed** means that Bowrain couldn't finish it. The cause is
in the server's log, under `forge delivery`. The next run tries again.

See [What a delivery writes](/server/connectors/github#what-a-delivery-writes).

## The desktop app cannot reach the server {#the-desktop-app-cannot-reach-the-server}

The Bowrain desktop app works against your server and keeps no copy of the
content, so it needs a connection to that server.

- **At launch**, the app shows that it can't reach your server. It retries on
  its own and opens your workspace once the server responds. If the server URL
  is wrong or the server has moved, choose **Use a different server** and sign
  in again.
- **While you work**, the connection indicator shows that the server is out of
  reach and offers **Retry**. The app reconnects on its own when the server is
  back. Wait for the indicator to clear before you continue editing.

If the browser reaches the same server while the desktop app does not, check
the server URL the app signed in to. See [The desktop app](/server/desktop-app).

## Sign-in or session problems {#sign-in-or-session-problems}

Access tokens are deliberately short-lived and the clients refresh them silently
in the background, so a session that has been idle usually recovers automatically. If
sign-in fails outright:

- **Refresh-token reuse.** If a refresh token is presented again more than 30
  seconds after its rotation, or more than three times in all within that
  window, the server invalidates the whole session family. Sign in again to
  start a fresh session.
- **Self-hosted redirect mismatch.** A sign-in that returns to an error after the
  identity provider usually means the OIDC client's redirect URI or public URL
  does not match the address the browser used. Confirm `BOWRAIN_OIDC_PUBLIC_URL`
  and the provider's registered redirect URI against your public HTTPS URL; see
  [Self-hosting](/server/self-hosting).
- **Clock skew.** Because sessions use short-lived, time-bounded tokens, a client
  whose clock is far off can fail validation. Correct the system clock.

## Where to see automation run logs {#where-to-see-automation-run-logs}

Automation runs are recorded per project. Each run captures its trigger, its
steps, and the outcome of each step; each step keeps its own log lines. In
**Settings**, the **Runs** tab of **Automations** shows the history: which runs
fired, which steps succeeded or failed, and the per-step logs for a failed step.
Check it when an
event-driven automation, such as drafting on push, did not do what you
expected. See [Automation](/server/automation).
