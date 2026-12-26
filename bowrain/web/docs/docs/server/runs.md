---
title: How drafting goes
sidebar_label: How drafting goes
description: Where Bowrain shows what it drafts, why drafting can wait, and what you do about each reason.
keywords: [drafting, runs, run now, stop, paused, out of credits, AI usage limit, AI outage, source text, try again, check translations again, older prompt]
---

# How drafting goes

Bowrain drafts in the background. **Home** shows how far it is, and when it
waits for something you can change.

[How content stays up to date](/server/staying-up-to-date) describes what a run
does with your content.

## On Home {#a-streams-state}

Pick a project at the top of the app and open **Home**. **Languages** has a row for
each language. The line under them shows how drafting goes:

| It shows | What it means |
| --- | --- |
| **Drafting now** | A run is at work. Select the words to open [its page](#a-runs-state). |
| **15 texts to draft** | These texts have no draft, or their draft is of an earlier original. **Run now** drafts them. |
| **Everything is drafted** | Nothing is left to draft. Translations may still wait for your approval. |

When drafting waits, the reason stands under that line. If you can do something
about it, it is under **Needs you** too.

### Start a run yourself {#run-now}

1. Click **Run now**.
2. Read what the run would draft. The window shows how many texts come from
   content memory, how many need AI and about how many
   [credits](/server/billing-and-credits) that costs.
3. Click **Run now** to start.

You need the permission to translate. The button is not there while a run is at
work. It is also not there while the source text is not ready, because the run
starts by itself once it is.

## The page of a run {#a-runs-state}

**Drafting now** opens the page of the run. So does a card under **What changed**
that lists what Bowrain drafted.

The page shows what started the run and when. Each language has a row: how many of its
texts are drafted, how many of those with AI and how many recycled, and how many
fail a check. **Details** has the messages of the run.

- **Stop** ends a run that is at work. What it drafted is saved.
- **Drafts wait for a person** has a **Review** button that opens those drafts.
- **Drafting failed** gives the reason. What the run drafted before that is
  saved.

## Why drafting waits {#held-work}

Drafts that are done stay, and nothing is charged twice.

| Reason | What to do |
| --- | --- |
| **No AI credits left** | The owner of the workspace selects **Buy credits**. See [Billing and credits](/server/billing-and-credits). |
| **The monthly AI limit is reached** | Wait for the first of the month, when the count starts again. The limit guards a workspace against runaway use. Whoever runs the Bowrain server can raise it. |
| **The AI provider rejects the key** | An owner or admin corrects the workspace's own key under **AI settings**. |
| **The AI provider's quota is used up** | An owner or admin raises the quota at the provider of the workspace's own key. |
| **The AI service is not available** | Nothing. Bowrain keeps trying the service, and goes on when it responds. |
| **Drafting waits for the source text** | Somebody corrects or approves the source text in kapi and pushes it. **Needs you** lists the documents. See [Reviewing the source first](/server/review#source-review-the-first-worklist). |
| **Drafting is off for this stream** | The stream belongs to a [pull request preview](/server/pull-request-previews) without drafts. Its texts wait for main, or until somebody turns drafting on. |

Bowrain checks the credits and the limits every minute. When a reason ends, it
starts a run or adds the texts to one that is at work. This is also true in a
project that [waits until somebody starts a run](/server/staying-up-to-date#draft-at-once-or-wait).

A run may already have counted its texts when you add credits. If **Languages**
still shows texts to draft after such a run, click **Run now**.

## Documents AI could not draft {#needs-a-person}

After three drafts of a document in one language that leave texts open, Bowrain
stops drafting that document in that language. The others go on. **AI could not
draft some documents** under **Needs you** lists them.

- Translate the open texts yourself. A link opens each document in its language.
- Or change the original. Bowrain then drafts the document again.
- If the cause was a fault that has since been fixed, a member who manages the
  project selects **Try again**. A run starts. What a person has translated since then stays.

[Troubleshooting](/server/troubleshooting#files-need-a-person) has the same action
for the API.

## Check translations again {#recheck}

**Check translations again** is on the page of a run that has ended, for a member
who manages the project. It starts a run that checks every translation without AI.
A translation that AI wrote and that fails a check is drafted again. What a person
wrote stays as it is. See
[Drafts fail the checks after a fix](/server/troubleshooting#recheck).

## Translations made with an older prompt {#older-prompt}

Now and then the instructions that Bowrain sends to the AI model change. **Needs
you** then shows how many AI translations were made with an older prompt, and about
how many credits it costs to translate them again:

- **Translate again** drafts them again on every stream and checks the result.
  What a person wrote stays as it is.
- **Keep** leaves them as they are. The choice comes back only after the next change.

Both need the permission to manage the project, and the audit log records who chose.

You can make the choice once for the project. Pick it, open **General** in
**Settings**, and set **When the AI prompt changes**. In the API this is the
project property `redraft_on_contract_change`:

| Setting | Value | What happens |
| --- | --- | --- |
| Ask | `ask` (the default) | You choose under **Needs you**. |
| Translate again | `always` | Each document is drafted again in its next run or check. |
| Keep them | `never` | They are kept. |

To set it with the API, send
`{"properties": {"redraft_on_contract_change": "always"}}` to
`PATCH /api/v1/<workspace>/<project>`.

In a terminal, `kapi up --redraft=redraft` and `kapi up --redraft=keep` choose for
the project before the server's run starts, and print how many translations the
choice covers. They need the same permission. Without the flag, the setting applies.

## In the terminal {#in-the-terminal}

[`kapi status`](/connect/commands#status) and a connected
[`kapi up`](/connect/commands#up) print one line for a stream whose drafting waits.
The reason is in brackets: `needs_credits`, `quota_exceeded`, `ai_unavailable`,
`provider_quota`, `needs_ai_key` or `source_not_ready`.

```text
stream main held (needs_credits) · 120 held · 2 need a person · 14 owed
```

*Held* texts wait for the reason to end. *Owed* texts have not been drafted yet.

## Related {#related}

- [How content stays up to date](/server/staying-up-to-date): what a run does
- [Troubleshooting](/server/troubleshooting): credits, documents AI could not draft, and checking again
- [Billing and credits](/server/billing-and-credits): credits and the monthly limit
- [Pull request previews](/server/pull-request-previews): streams for a pull request
