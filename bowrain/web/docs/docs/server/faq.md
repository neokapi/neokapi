---
title: FAQ
sidebar_position: 22
description: Answers about choosing Bowrain, self-hosting, credits, AI provider keys, data export, supported formats and review statuses.
---

# Frequently asked questions

## When do I need Bowrain, and when is kapi enough? {#when-do-i-need-bowrain-and-when-is-kapi-enough}

kapi stores the context graph for one project: it reads and writes many
content formats, runs checks and uses local content memory, all from local
files, with no server or account. Bowrain is the platform that stores voice
profiles, terms and content memory once for every project, surface and
teammate, and adds real-time collaboration, connectors, automation, versioned
history, and corrections that become enforced checks.

kapi on its own is enough when one person works from one checkout. Use Bowrain
when:

- content is stored in systems outside that checkout;
- several projects or surfaces should share one memory;
- several people work on the same content;
- you need shared review decisions.

The full comparison is in
[How Bowrain and kapi fit together](/getting-started/kapi-vs-bowrain).

## Can I self-host Bowrain? {#can-i-self-host-bowrain}

Yes. Bowrain is available under the AGPL-3.0 license, or under a commercial
license, and runs as a set of Docker services (server, worker, PostgreSQL, a job
queue, and the web UI) behind your own OIDC provider. A self-hosted deployment
runs without the billing pipeline: no credit limits, no plan gates. See
[Self-hosting](/server/self-hosting).

## Do bring-your-own-key runs consume credits? {#do-bring-your-own-key-runs-consume-credits}

No. When a workspace configures its own AI provider key, drafting and check
operations run against that provider account, and those runs are not metered
against Bowrain credits. (Usage is still counted internally, for abuse
protection.) Credits are only spent when an operation uses the shared platform
provider. See [Security and privacy](/server/security-and-privacy#bring-your-own-ai-keys).

## What happens to my data if I leave? {#what-happens-to-my-data-if-i-leave}

Bowrain stores the text of your files, and the files stay with you. In a
[connected folder](/connect), `kapi pull` writes the translations beside the
originals, in the same format. The kapi CLI also exports the shared stores in open interchange
formats: `kapi memory export` writes TMX, and `kapi terms export` writes TBX, CSV or
JSON. A self-hosted deployment additionally stores everything in a PostgreSQL
database you can back up directly.

## Which formats are supported? {#which-formats-are-supported}

Bowrain reads and writes the same formats the neokapi engine supports: document
formats, data formats, subtitle formats, office formats, and bilingual
interchange formats. The generated
[format reference](https://neokapi.github.io/formats) lists the current set.

## Does Bowrain train models on my content? {#does-bowrain-train-models-on-my-content}

No. Bowrain has no model-training pipeline. Your content is sent to an AI provider
only to carry out an operation you initiated, a draft or a quality check,
and, with a bring-your-own key, that request goes to your own provider account.
The platform's analytics measure product usage, not content (see
[Security and privacy](/server/security-and-privacy#analytics)).

## How do review statuses work? {#how-do-review-statuses-work}

Each language of a text has a status of its own, so approving the French changes
nothing in the German. A translation waits for approval until a person approves it,
or until the checks do under your
[review plan](/reviewing-a-large-project#5-settled-by-the-checks). A translation you
reject gets a new draft, which waits for approval again.

In a [document](/server/project-overview#document), **Not translated**, **Waiting for
approval** and **Rejected** show only the translations with that status. See
[Review](/server/review).

## Can I use my own machine-translation provider? {#can-i-use-my-own-machine-translation-provider}

Bowrain drafts with AI (large language model) providers, not dedicated
machine-translation engines. You can bring your own key for any provider the
engine's [translate tool](https://neokapi.github.io/reference/tools/translate)
supports, including a locally hosted model, and drafting runs against it.
Dedicated MT providers are not part of the product.

## I have a question that is not here {#i-have-a-question-that-is-not-here}

Contact **hello@bowrain.cloud**.
