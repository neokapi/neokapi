# Review the meaning before the translation

**Open for founder review.** No product change, owner or delivery order
has been agreed. The three options below can be accepted, changed or
declined separately. Record each accepted choice in an issue or a change
to the relevant architecture decision before treating it as a plan.

## Start with one decision in this repository

The [project manifest](../../kapi.yaml) has one project identity. The neokapi docs
explain a framework to developers. The Bowrain docs explain shared review to
the people responsible for it. Both use the channel name `docs`. They bind
different voice profiles through the products `neokapi` and `bowrain`.

Take *workspace*. In kapi it can mean the local data shared by a person's
checkouts. In Bowrain it can mean the place where members share projects and
permissions. A writer should see the intended meaning and a sentence from the
relevant guide before choosing a word. A reviewer should be able to accept
the meaning without committing to how every language expresses it.

Start with two candidate meanings. Ask a maintainer to decide whether they
need distinct concepts. If they do, give them separate identities and scope
each to the relevant product and channel. If they mean the same thing, reuse
one concept. A shared spelling alone is insufficient evidence for either
decision. Leave the actual terms store unchanged until that review.

## What a reviewer needs

When a language lacks an agreed term, the person responsible needs a
way to reach the concept from the review plan. They need to see what
keeping it will change, enter wording even if nobody has suggested any,
and tell whether a draft passed because the wording was right or because
there was no applicable rule.

## Proposed workflow

1. **Confirm the audience and scope.** Start from a collection or a file.
   Show its product, channel, source and target languages, and the voice
   profile that applies. Link back to `kapi.yaml` when the binding is wrong.
   A reviewer with no permission to change it should see who can.
2. **Decide the concept.** Show the definition, source sentence, affected
   files and existing meanings with the same spelling. Offer to use an
   existing concept, keep this one for the project, or dismiss the candidate.
   Show the scope before saving. Keep promotion to the workspace separate.
   For a name that stays verbatim, request a reviewed do-not-translate
   change and show that it is pending until it takes effect.
3. **Choose wording by language.** Keep the meaning and source example on
   screen. Show one row per requested language. Distinguish a missing term,
   a suggestion, a usable translation and a name kept verbatim. Let the
   reviewer type a term with or without a suggestion. Show the preferred
   wording, accepted alternatives and forms separately. Rejecting a suggestion
   leaves that language open. A person may defer it or hand it to another
   reviewer without losing the source decision.
4. **Check the affected text.** Link each decision to a few uses and the
   total number of affected blocks. After a change, show which languages
   need a new check and which drafts have findings. Show the effective rule
   and its origin when a `kapi.yaml` takes precedence. Keep coverage separate
   from findings. Preserve the project's review policy and allow work in
   other languages to continue.

## Three choices for review

**Should the plan open the language under review?** In Bowrain web, open the project's
context deck from the plan. Link each missing-language count to that
language, and keep a separate link to Rules. Reuse the server's ordering,
permissions, allowed actions and decision basis. Keep the mobile actions
and their meanings. Show when another reviewer owns a language. A review
plan can count missing terms even when there is no pending card, so show
that distinction explicitly.

**Should reviewers be able to supply the first translation?** Add a server operation for
one concept and locale with the revision the reviewer saw. Recheck scope,
language grants and separation of duties at write time. A person entering
new wording is its author. Route it to another reviewer where policy
requires that. Record both authorship and approval. On concurrent edits,
show the current proposal or decision and ask the reviewer to compare.
Reuse the existing decision and change-set paths. Keep writes to the
context log behind admission. Keep existing clients working.

**Should local tools explain the effective wording?** The framework could
resolve one concept for a language pair and report eligibility,
accepted forms and why a rule is absent. Use it for checks and coverage.
The host should resolve project scope, overrides in `kapi.yaml` and occurrences.
kapi and kapi-desktop can then show the effective wording beside a file.
A connected checkout should link to the pending server decision. Keep
permissions, assignments, jobs and review history in Bowrain. Local use
must continue to work offline without server packages.

## Verify on the two guides

Use a disposable project with both documentation profiles and the same
channel name. Use a real target language in the fixture. This repository's
active pseudo-language exercises processing but cannot establish whether a
translation fits its audience.

| Action | Evidence of success |
| --- | --- |
| Keep a source term on one product's docs | Both guides resolve their own voice. Only the selected guide gains the term. A new checkout of the same project resolves it too. |
| Add a language with no model available | The reviewer can supply a translation from the plan without importing a file. Missing wording remains visible until accepted. |
| Reject a translation and keep a different one | The source decision survives. The rejected suggestion stays out of drafting. The next check accepts the chosen term and its declared forms. |
| Mark a product name to stay verbatim | Reviewers see the pending change. Once effective, no translation is requested for that name and a draft dropping it fails. |
| Two people edit the same language | The later reviewer sees the newer decision. A stale edit cannot silently replace it. |
| A `kapi.yaml` overrides one term | The review, local check and server check identify the effective wording. The stored concept keeps its own wording. |

For a first trial, record where each reviewer starts and whether they can
finish the source and target decisions from the plan without switching
clients. Compare a manual translation with one based on a suggestion.
Track repeated decisions and unresolved languages separately from the
number of document findings.
