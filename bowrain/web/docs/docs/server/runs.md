---
sidebar_position: 5
title: How drafting goes
sidebar_label: How drafting goes
description: Where you see what Bowrain drafts, why drafting can wait, and what to do about each reason.
keywords: [drafting, runs, run now, stop, paused, out of credits, AI usage limit, AI outage, source text, try again, check translations again, older prompt]
---

# How drafting goes

Bowrain drafts in the background. The project's **Home** shows how far it is. If drafting
waits for something you can change, it is under **Needs you**.

## On Home {#a-streams-state}

| Under **Languages** you see | It means |
| --- | --- |
| **Drafting now** | A run is at work. Select the words to follow it |
| **15 blocks to draft** | These blocks have no draft yet, or the draft is of an earlier original |
| **Everything is drafted** | Nothing is left to draft. Translations may still wait for your approval |

### Start a run yourself {#run-now}

Click **Run now**. You first see how many blocks come from content memory, how many need AI
and about how many [credits](/server/billing-and-credits) that costs. With
[your own AI key](/server/billing-and-credits#bring-your-own-ai-key) it costs none.
**Left for a person** counts the blocks in
[documents AI could not draft](#needs-a-person). Click **Run now** once more to start.
Without credits, you can start a run only when content memory has some of the blocks.

On a large project the numbers can be from an earlier count. A line below them then shows
when they were counted, and they change when the new count is ready.

You need the permission to translate. There is no button while a run is at work, or while
the original is not ready: the run then starts by itself.

## Why drafting waits {#held-work}

What is drafted stays, and nothing is charged twice. Drafting continues by itself when the
reason ends.

| Reason | What to do |
| --- | --- |
| **No AI credits left** | The owner selects **Buy credits**, or an owner or admin adds your workspace's own key under **AI settings**. See [Billing and credits](/server/billing-and-credits) |
| **Files wait for AI credits** | The same. Bowrain reads the files for names and terms when there are credits again |
| **The monthly AI limit is reached** | Wait for the first of the month. Whoever runs the Bowrain server can raise the limit. On a trial, on Pro and on Team, only work on your own AI key counts for the default limit |
| **The AI provider rejects the key** | An owner or admin corrects your workspace's key under **AI settings** |
| **The AI provider's quota is used up** | An owner or admin raises it at your AI provider |
| **The AI service is not available** | Nothing. Bowrain keeps trying |
| **Drafting waits for the source text** | Correct or approve the original. **Needs you** lists the documents. [Why](/server/review-rules#source-review-the-first-worklist) |
| **First import not translated** | Press **Translate now**. You see the number of files and the credits first. [Why](/server/connectors/github#first-import) |
| **Drafting is off for this stream** | The stream belongs to a [pull request](/server/pull-request-previews) without drafts. Turn drafting on there, or wait until it is merged |

If **Languages** still shows blocks to draft after you added credits, click **Run now**.

## Follow or stop a run {#a-runs-state}

**Drafting now** opens the page of the run. Each language shows how many blocks are
drafted, how many of those with AI and how many recycled, and how many fail a check.
**Stop** ends it, and what it drafted is saved. **Drafting failed** gives the reason.

## Documents AI could not draft {#needs-a-person}

After three drafts that leave blocks open, Bowrain stops drafting that document in that
language. It is listed under **Needs you**.

- Translate the open blocks yourself, or change the original. Bowrain then drafts it again.
- If the cause was a fault that has been fixed, a member who manages the project selects
  **Try again**. What a person has translated since then stays.

## Check translations again {#recheck}

This button is on the page of a run that has ended, for a member who manages the project.
It checks every translation without AI. An AI translation that fails is drafted again, and
what a person wrote stays. An approved translation also stays if it lacks only a word that
[a region takes from its language](/server/terminology#regions). See
[Drafts fail the checks after a fix](/server/troubleshooting#recheck).

## Translations made with an older prompt {#older-prompt}

Now and then the instructions Bowrain gives the AI model change. **Needs you** then shows
how many translations are older, and what it costs to translate them again. Choose
**Translate again** or **Keep**. What a person wrote always stays.

To choose once for the project, set **When the AI prompt changes** under **General** in
**Settings**. Both need the permission to manage the project.

<details>
<summary>In a terminal or a script</summary>

[`kapi status`](/connect/commands#status) and a connected [`kapi up`](/connect/commands#up)
print one line for a stream whose drafting waits, with the reason in brackets:

```text
stream main held (needs_credits) · 120 held · 2 need a person · 14 owed
```

| Code | Reason |
| --- | --- |
| `needs_credits` | No AI credits left |
| `quota_exceeded` | The monthly AI limit is reached |
| `read_only` | The trial or the subscription of the workspace has ended |
| `needs_ai_key` | The AI provider rejects the key |
| `provider_quota` | The AI provider's quota is used up |
| `ai_unavailable` | The AI service is not available |
| `source_not_ready` | Drafting waits for the source text |
| `first_import` | First import not translated |

*Held* blocks wait for the reason to end. *Owed* blocks have not been drafted yet.

For older prompts, use `kapi up --redraft=redraft` or `kapi up --redraft=keep`. The
command records the choice before the run starts and prints how many translations it
covers. In the API the setting is the project property `redraft_on_contract_change`, with
`ask` (the default), `always` or `never`: send
`{"properties": {"redraft_on_contract_change": "always"}}` to
`PATCH /api/v1/<workspace>/<project>`.

</details>

## Related {#related}

- [How content stays up to date](/server/staying-up-to-date): what starts a run
- [Billing and credits](/server/billing-and-credits)
- [Troubleshooting](/server/troubleshooting)
