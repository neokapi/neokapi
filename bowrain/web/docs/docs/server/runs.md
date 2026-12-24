---
title: Run states
sidebar_label: Run states
description: What each state on a project's Runs page means, why work is held, when work resumes, and what you can do when a stream needs a person.
keywords: [runs, run states, held, needs a person, waiting for review, behind, up to date, out of credits, AI usage limit, AI outage, recheck, try again, older prompt]
---

# Run states

On **Home**, a project's **Runs** page answers one question for each stream: is
Bowrain still working on it, and if not, why not. Most states resolve on their own.
This page says which ones wait for you, and what you do about them.

For how a run drafts and checks content, see
[How content stays up to date](/server/staying-up-to-date).

## A stream's state {#a-streams-state}

Each stream shows one state, with the work behind it beside the badge, such as
*14 owed* or *3 held: needs credits*.

| State | Meaning | What happens next |
| --- | --- | --- |
| **Working** | A run is drafting or checking the stream now. | Nothing for you to do. |
| **Held** | Some work waits on something outside the content: credits, the AI usage limit, the AI service, or source that needs review first. | Check [what will release the hold](#held-work). |
| **Needs a person** | Drafting failed three times for some files in a language, so they are left for a person. | A person translates them, or a manager selects **Try again**. |
| **Behind** | Work is owed and no run has picked it up yet. | A run starts on the next trigger, or when you select **Run now**. |
| **Up to date** | Nothing is owed. | Nothing. Translations may still wait for review. |

When more than one applies, the page shows the first in this order.

## A run's state {#a-runs-state}

Each run in the list ends in one state:

- **Running**: the run is in progress.
- **Up to date**: the run took everything as far as it
  can go without a person.
- **Waiting for review**: the run finished, and the rest waits for a reviewer
  in the project's [review](/server/review).
- **Failed**: the run stopped on an error, shown on the run.
- **Canceled**: someone canceled it.

A run's banner explains anything held or left. The banners below are the ones
you can act on.

## Held work {#held-work}

Held work keeps what is done so far. Nothing is lost and nothing is charged
twice.

- **Out of credits.** The workspace has spent its AI credits. Buying a credit
  pack or receiving a grant from Bowrain triggers a balance check. See
  [Billing and credits](/server/billing-and-credits).
- **AI usage limit reached.** The workspace reached its monthly AI usage limit.
  The hold clears when the limit resets or someone raises it enough to cover usage.
- **Waiting for the AI service.** The AI service Bowrain uses is unavailable.
  Bowrain detects the outage, alerts its operators and holds the work instead
  of failing it. It keeps checking the service, and releases held work across
  the platform once it answers again.
- **Source not ready.** Some source has not reached the level the project
  requires before translation. **Review source** opens the source review.

Bowrain checks credit and usage limits every minute. When a hold clears,
Bowrain starts a run or adds the work to a run already in progress. This
also applies to projects that run manually.

For example, you add credits just as a run finishes. The run may have
already checked which translations it needs to draft. If your project
[uses manual runs](/server/automation#catching-up-on-every-push) and the
stream still shows **Behind** after that run ends, go to **Runs** and
select **Run now**. The next run picks up the outstanding work.

A [pull request preview](/server/pull-request-previews) with drafting off also
shows as **Held**. Its blocks are left for main, and they cost nothing until
someone turns drafting on.

## Needs a person {#needs-a-person}

A file in one language that three drafts in a row leave unfinished stops being
drafted. The rest of the stream keeps going. The **Needs a person** banner lists
it, and the work goes back to the runs when its source changes or a person
translates it.

When the failures came from a fault that has since been fixed, a member who
manages the project selects **Try again**. The files go back to drafting and a
run starts. Files a person translated in the meantime stay as the person left
them. [Troubleshooting](/server/troubleshooting#files-need-a-person) gives the
API form.

## Recheck {#recheck}

**Recheck** appears on the *Needs a person* and *Waiting for review* banners
for a member who manages the project. It starts a run that checks every
translation again with no AI, and drafts again each failing translation a model
wrote. Translations a person wrote stay as they are. See
[Drafts fail the checks after a fix](/server/troubleshooting#recheck).

## Translations made with an older prompt {#older-prompt}

When Bowrain changes the instructions it gives the AI model, translations made
under the earlier instructions are marked as made with an older prompt. The
Runs page then shows how many there are and what translating them again would
cost in credits:

- **Translate again** drafts them again on every stream, and checks the
  result. Translations a person wrote stay as they are.
- **Keep** marks them as current. They are not offered again until the next
  change.

Both need the manage project permission and are recorded in the audit log.
A change to the wording alone marks nothing: translations made under the same
instructions in other words stay current.

The project setting **When the AI prompt changes** decides whether Bowrain
asks. In the API it is the project property `redraft_on_contract_change`:

| Setting | Value | What happens |
| --- | --- | --- |
| Ask | `ask` (the default) | The banner waits for a person to choose. |
| Translate again | `always` | They are drafted again on each item's next run or recheck. |
| Keep them | `never` | They are kept. |

Pick the project, open **General** in **Settings** and set **When the AI prompt
changes**. Or use
`PATCH /api/v1/<workspace>/<project>` and the body
`{"properties": {"redraft_on_contract_change": "always"}}`.

`kapi up --redraft=redraft` and `kapi up --redraft=keep` make the same choice
for the project before the server's run starts, and need the same permission.
The run reports how many translations the choice covered. Without the flag,
the setting applies.

## In the terminal {#in-the-terminal}

[`kapi status`](/connect/commands#status) and a connected
[`kapi up`](/connect/commands#up) print one line for a stream that is held, needs
a person or is behind. The reason in brackets is the hold reason:
`needs_credits`, `quota_exceeded`, `ai_unavailable`, `provider_quota`,
`needs_ai_key` or `source_not_ready`.

```text
stream main held (needs_credits) · 120 held · 2 need a person · 14 owed
```

## Related {#related}

- [How content stays up to date](/server/staying-up-to-date): what a run does
- [Troubleshooting](/server/troubleshooting): credits, files that need a person, and rechecks
- [Billing and credits](/server/billing-and-credits): credits and the monthly limit
- [Pull request previews](/server/pull-request-previews): streams for a pull request
