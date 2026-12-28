---
title: FAQ
sidebar_position: 22
description: Short answers about kapi and Bowrain, hosting it yourself, AI keys, your data, formats and approvals.
keywords: [faq, questions, self-hosting, credits, formats, machine translation, bowrain]
---

# Frequently asked questions

## Do I need Bowrain, or is kapi enough? {#when-do-i-need-bowrain-and-when-is-kapi-enough}

kapi is enough when one person works in one repository or folder. Use Bowrain when several
people work on the same content, when several projects share words and a voice, or when the
content is in a website or a design tool. See
[kapi and Bowrain](/getting-started/kapi-vs-bowrain).

## Can I run Bowrain myself? {#can-i-self-host-bowrain}

Yes, under the AGPL-3.0 license or a commercial one. It runs as Docker services with your
own sign-in provider. Its workspaces have [no limits and no plans to
buy](/server/self-hosting#workspace-plan). See
[Self-hosting](/server/self-hosting).

## Does my own AI key use credits? {#do-bring-your-own-key-runs-consume-credits}

Drafting, checks, and finding and proposing terms with your own key use none. A
[context scan](/server/context-scan#credits-and-quota) that somebody starts and a rewrite in
the phone app do, because they run on Bowrain's AI. See
[all kinds of work](/server/billing-and-credits#bring-your-own-ai-key).

## Can I use my own machine translation provider? {#can-i-use-my-own-machine-translation-provider}

Bowrain drafts with AI language models. You can use your own key for any provider that the
[translate tool](https://neokapi.github.io/reference/tools/translate) supports, including a
model you host. Machine translation engines are not supported.

## Does Bowrain train models on my content? {#does-bowrain-train-models-on-my-content}

No. Your content is sent to an AI provider only for an operation that uses AI. See
[Security and privacy](/server/security-and-privacy).

## What happens to my data if I leave? {#what-happens-to-my-data-if-i-leave}

Your files stay with you, and translations are written beside them. Terms and approved
wording [export to open formats](/server/security-and-privacy#your-content-ownership-and-export).

## Which file formats work? {#which-formats-are-supported}

Documents, data files, subtitles, office files and exchange formats for translation. The
[format reference](https://neokapi.github.io/formats) lists them all.

## If I approve the French, is the German approved too? {#how-do-review-statuses-work}

No. Each language is approved on its own, by a person or by the checks under your
[review plan](/reviewing-a-large-project#5-settled-by-the-checks). See
[Review](/server/review).

## My question is not here {#i-have-a-question-that-is-not-here}

Look in [Troubleshooting](/server/troubleshooting), or write to **hello@bowrain.cloud**.
