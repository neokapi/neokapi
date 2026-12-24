---
sidebar_position: 3
title: Quick start
slug: /quickstart
description: Get content into a Bowrain workspace, from the systems where it is already stored, from a repository with no pipeline, or from a developer's checkout.
keywords: [quick start, bowrain, connectors, workspace, context scan, review, publish, kapi]
---

# Quick start

Choose one article or screen your team already trusts. Identify its
audience and a term that readers need to recognize. For example, which
screen does *dashboard* open? Start with that meaning when you
[review the term in each language](/server/terminology#review-a-term).

Bring in the source through the route that fits where you keep it.

| Your source is in | Start here | Anything to install? |
| --- | --- | --- |
| A content platform, a design tool, or documents | [From your content](#from-your-content) | No |
| A repository without a CI pipeline | [From a repository](#from-a-repository) | No |
| A repository a developer works in every day | [From a checkout](#from-a-checkout) | The kapi CLI |

## From your content {#from-your-content}

You write and publish content, and you want it to fit its audience, possibly
in more languages too. There is nothing to install. Open
[app.bowrain.cloud](https://app.bowrain.cloud) (or your own server) and sign
in. Bowrain creates a personal workspace on your first login.

1. **Establish the context.** Run a [context scan](/server/context-scan) over
   content you already trust. It proposes the axes your content varies along, a
   voice profile and term candidates for you to review and approve. The
   workspace adds terms and content memory as you work.
2. **Create a project** and bring content in. Upload files directly in the web
   app, or connect the systems that store your content (WordPress, HubSpot,
   Figma) to import source and publish results back. See
   [First login and first project](/server/getting-started) and
   [Connectors](/server/connectors).
3. **Review the context.** In the project's [review plan](/reviewing-a-large-project),
   confirm the product, channel and languages. Decide the source terms and
   check which translations still need a decision.
4. **Check the article.** A [run](/server/staying-up-to-date) may already have drafted it.
   Read the findings against the terms you chose. Check a sentence in each
   language you review.
5. **Review and publish.** Step through the [review session](/server/review),
   approve what is right (a recurring correction can
   [become a rule](/server/context-voice)), then export, or publish back
   through the connector.

The end-to-end path for this route is
[Publish on brand](/server/publish-on-brand).

## From a repository {#from-a-repository}

Your source files are in a GitHub or GitLab repository, and you don't want to
add a pipeline to it. Connect the repository server-side. A push webhook starts
a run, and the results are delivered as **one open pull/merge request** that
each later delivery updates in place.

You install nothing and check nothing out. The server stores the credentials
and runs the work. With a GitHub App registered for your server, the only
per-repository step is to install the app on the repository and bind it to a
project.

See the [GitHub / GitLab connector](/server/connectors/github) for setup, and
[The Bowrain GitHub App](/cli/ci/github-app) for the walkthrough.

## From a checkout {#from-a-checkout}

Use the [kapi connector](/server/connectors/kapi#setting-it-up) when
the writer needs the result back in a working tree. Connect the checkout
to the intended workspace and check the languages and files in the recipe.
Send the source to Bowrain. Use the same [review plan](/reviewing-a-large-project)
to decide terms and review exceptions. The writer can then pull the
results and inspect the changed files before committing them.

## Next steps {#next-steps}

- [Connectors](/server/connectors): every route into a workspace, side by side
- [The loop](/the-loop): one sentence, from the first draft to the next
- [How content stays up to date](/server/staying-up-to-date): what a run does and who starts it
- [Publish on brand](/server/publish-on-brand): the content route, end to end
- [Continuous integration](/cli/ci/overview): pipelines and the ship gate
- [Walkthrough](/walkthroughs/bowrain-getting-started): the developer route on video
