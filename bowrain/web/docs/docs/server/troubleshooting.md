---
title: Troubleshooting
sidebar_position: 21
description: Find what you see on the screen, why it happens and what to do. For the app, the phone, drafting, connected tools and sign-in.
keywords: [troubleshooting, help, error, credits, sync failed, sign-in, desktop app, phone, bowrain]
---

# Troubleshooting

Find what you see, then what to do about it.

**A push or pull stops?** See [When a push or pull stops](/connect/troubleshooting). To
transfer everything again, also what has not changed, use `kapi push --force` or
`kapi pull --force`.

## On your phone {#on-your-phone}

| What you see | Why, and what to do |
| --- | --- |
| **A correction was not saved** | Somebody changed the block after you read it. **See your correction** shows both. **Save my version** writes yours over it, and **Keep the current text** leaves it. Your wording stays on the phone until you choose. |
| **A translation has no card** | It takes more than the phone shows: it was rejected, it fails a check, it is long, or the original changed after it was approved. Open [Review](/server/review) on a computer. |
| **You cannot approve a block you wrote** | Your workspace requires a second person. See [Members and roles](/server/members-and-roles#governance-controls). |
| **A change to a term is still waiting after you kept it** | A colleague's change to the same rule waits for review, so your answer is saved as a suggestion. |
| **The app is in the wrong language** | It follows the language of the phone. Change it in the phone's settings, under Bowrain. |

## On a document {#on-a-document}

| What you see | Why, and what to do |
| --- | --- |
| **Shown as plain layout** | Bowrain shows the text with its headings, lists and tables, and not the page's own design. That is how it shows a Markdown file, for example. |
| **Colours differ from your file** | A colour that is hard to read is shown lighter or darker. The background of a slide, the colour of empty cells, conditional formats and a web page's separate style sheet are not shown. In a translation, neither is the colour of single words. Your file keeps them all when you [download the translation](/server/documents#download-the-translation). |
| **No Edit on the original** | The text comes from a repository or a connected tool. Correct it there, and the next push or sync brings it to Bowrain. |
| **Nothing is checked here** | No voice is set for the document. [Set it for the project](/server/context#the-steps). |
| **No translation is ready yet**, in the download | The file gets approved translations. Approve them first, or let the project [ship without review](/server/review-rules#ship-states). |
| **The block could not be read**, from a link | You may not see this project. Ask a project manager for [access](/server/members-and-roles#project-level-members). |
| **billing.md is no longer in the project**, from a link | The document, or the block the link points to, was removed after the link was copied. |

## Drafting {#drafting}

[Why drafting waits](/server/runs#held-work) lists every reason you can see on **Home**.

### AI drafting is paused {#ai-operations-are-blocked-out-of-credits}

The workspace has no AI credits left. Editing, review, pushing and pulling go on.

- **Wait**, on a paid plan. New credits come with the next payment on Pro and Team, and on the
  1st of the month at 00:00 UTC on Enterprise. **Billing** shows the day. The trial credits do
  not return.
- **Buy credits**, subscribe, or change from Pro to Team. The owner does this under
  **Billing** in **Settings**.
- **Use your own AI key.** An owner or admin adds it under **Connections**.

See [Billing and credits](/server/billing-and-credits).

### AI could not draft some documents {#files-need-a-person}

Three drafts of a document in one language left blocks open, so Bowrain stopped drafting it.
Translate the open blocks, or change the original. If the cause was a fault that has been
fixed, a member who manages the project selects **Try again** under **Needs you** on
**Home**. A document that a person has translated in since then stays with that person.

### Drafts fail the checks after a fix {#recheck}

Bowrain checks translations again when a term or the voice changes. After a fault in
Bowrain has been fixed, nothing does that by itself. A member who manages the project
selects **Check translations again** on [the page of a run](/server/runs#recheck). It uses no
AI. An AI draft that fails is written again. What a person wrote stays, and so does
a translation that is the same as its original.

<details>
<summary>Do both from a script</summary>

Send a `POST` request. The body can be empty, or limit it to one `locale`.

| To | Address under `/api/v1/<workspace>/<project>/convergence/streams/<stream>` | Also in the body |
| --- | --- | --- |
| Try again | `/needs-person/try-again` | `items`, a list of documents |
| Check again | `/recheck` | |

The answer has the `run_id` of the new run. **Try again** also lists the `reopened` and
`kept` documents. Both are recorded in the audit log under your name.

</details>

## Connected tools {#connected-tools}

### A sync failed {#a-connector-sync-failed}

Open the connector under **Connections** in **Settings**. The error usually shows the
cause, such as an expired sign-in or a site that cannot be reached. Correct it, then start
the sync again: Bowrain does not repeat a failed sync by itself. Only what changed is
transferred. See [Connectors](/server/connectors).

If the error is about redaction rules, see
[A project with redaction rules](/server/connectors/github#redaction-rules).

### A translation is missing from the pull request {#a-translation-is-missing-from-the-pull-request}

The pull request lists each file that was left out, with the reason. Usually the original is
not on the tracked branch, or it changed after Bowrain read it. Push to the branch, or
choose **Fetch now** on the connector.

If **Delivery** on **Home** shows **The last delivery failed**, the next run tries again. On
your own server, the cause is in the server's log under `forge delivery`. See
[What a delivery writes](/server/connectors/github#what-a-delivery-writes).

### An automation did not run {#where-to-see-automation-run-logs}

Pick the project, open **Automations** in **Settings** and choose **Runs**. It lists each
run with its steps, and the log of a step that failed. See
[Automation](/server/automation).

## Sign-in and connection {#sign-in-or-session-problems}

| What you see | Why, and what to do |
| --- | --- |
| You are signed out | Sign in again. A session ends for safety when an old copy of it is used |
| No code arrives | Check the address on the page, and your spam folder. Then choose **Send a new code** |
| A code does not work | Use the newest one, in the browser in which you asked for it. A code works for a few minutes only |
| There were too many codes or tries | Wait for the time on the page. Then start the sign-in again |
| Sign-in fails at once | The clock of your computer may be wrong. Correct it and try again |
| You come back to an error after signing in, on your own server | The address registered with your sign-in provider differs from the one the browser used. Compare it with `BOWRAIN_OIDC_PUBLIC_URL`. See [Self-hosting](/server/self-hosting) |

### The desktop app cannot reach the server {#the-desktop-app-cannot-reach-the-server}

The app tries again on its own. Wait until the message is gone before you go on editing.
If the browser reaches the same server, the app may use another address: choose **Use a
different server** and sign in again. See [The desktop app](/server/desktop-app).

## Not here? {#not-here}

Look in the [FAQ](/server/faq), or write to **hello@bowrain.cloud**.
