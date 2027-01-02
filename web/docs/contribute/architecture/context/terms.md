---
id: terms
sidebar_position: 8
title: "Terms"
description: "Architecture decision: terminology is concept-oriented. A Concept groups terms across locales, with status, forms and validity. The project's terms store is the authoritative copy, and bundles are used to exchange it. One pass finds every declared term in a text. One gate merges the rules from the store with the rules from kapi.yaml."
keywords: [terms, terminology, Concept, TBX, terms store, concept-oriented, validity, term rules, do-not-translate, span facts, architecture decision, neokapi]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Terms

## Summary {#summary}

Terminology is **concept-oriented**. A `Concept` groups terms across locales.
Each term has a status, declared surface forms, grammatical metadata and an
optional validity window. The `Terminology` interface has in-memory and SQLite
backends, a tiered lookup, typed relations between concepts, and TBX import
and export.

The project's terms store is the authoritative copy. A `.terms.json` bundle
contains the same data for exchange and review. Every "write this, not that"
rule is a term. A voice profile contains no such rules
([Voice profiles](voice-profiles.md)). One pass, `terms.Locate`, finds every
declared term in a text and returns run-anchored occurrences. The term can be
declared in the store, in a tool's `term_rules:` or in a voice file's `terms:`.
One gate merges the rules from the store with the rules from `kapi.yaml`, so
every surface that checks terminology applies the same rules to a text.

## Context {#context}

A flat word list cannot express that *bug*, *defect* and *issue* are terms for
one concept. It also cannot express that *bug* is preferred in engineering
documentation and deprecated in customer-facing text. The framework needs:

- progressive complexity: start from a word list and grow into concepts
  without rewriting data;
- terms as pipeline annotations, with no separate service;
- run-anchored positions, so an interface can highlight inside a fragment;
- a distinction between curated entries, do-not-translate markers and
  candidates that a model proposed.

TBX (ISO 30042:2019) is the interchange format for concept-oriented data.
Native storage is SQLite. TBX is used for import and export.

## Decision {#decision}

### The concept model {#the-concept-model}

A term has its text, locale, status (proposed, approved, preferred,
admitted, deprecated, forbidden), part of speech, gender, note, a competitor
flag, an optional validity, its forms, and a mark that its list of forms is
complete. A `Concept` has an id, domain,
definition, its terms across locales, and two markings: do-not-translate and
advisory.

- **Forms** are the other surface shapes of a term in its own language, such
  as the Norwegian plural *varsler* for *varsel*. A form is a spelling and has
  no status. An alternative word is a separate term. Forms are declared,
  because the shapes of a word differ per language. `kapi terms expand`
  proposes them once, at authoring time, and writes them where a reviewer can
  read them. The regular forms of an English term follow from its spelling. Any
  other form comes from a model. Matching therefore stays deterministic.
- **Exact** marks a term whose list of forms is complete, also when it is empty.
  No surface offers another form for it, and `term-check` finds an English source
  term by this list alone, without its regular endings. A person sets it by
  leaving out a form that was offered.
- **Do-not-translate** marks a concept whose source term is the same string in
  every language, such as a product name, a trademark or a format acronym. The
  marking is independent of whether a target term exists.
- **Advisory** makes a use of the concept's forbidden, competitor or retired
  terms report without failing. When it is unset, such a use fails.

A bilingual CSV row supplies one term per language. Both terms take the
row's status, which defaults to approved. A monolingual row can establish
the meaning and the source wording before anyone translates it. Locales are stored
in canonical BCP-47 form, so a check in `en-US` finds a term recorded under
`en_US`.
The structs, the interface and the TBX extensions are in the
[terminology data model](../../implementation/context/terminology-data-model.md).

### Storage and bundles {#the-terms-store-is-the-truth-a-bundle-is-how-it-travels}

Terminology is authored content. A person decides what is do-not-translate
and what the preferred wording is. kapi stores those decisions in the
project's terms store in the user's workspace
([the context store and graph](context-store-and-graph.md)). Every checkout,
branch and worktree of the project reads them from there. Every read uses that
store: the terminology gate, `kapi terms lookup`, retrieval and the governing
fingerprint. Every write goes to that store. A `term` operation through
`kapi apply` writes the store and records a context operation
([Context operations](context-operations.md)).

A terms bundle (`kind: "kapi-terms"`) serializes the store as JSON.
`kapi terms export` writes one and `kapi store import` reads one. The default
path is `.kapi/terms.json`. A project has exactly one set of terms, so one
conventional path is enough. The content memory, by contrast, has a bundle per
surface ([Content memory](content-memory.md)). `kapi.yaml` contains no terms
file path. A profile may bind a standalone store by name with `termstore:`. With empty project tables,
profile bindings and declared rules can still govern the text. If a checkout has a bundle
beside an empty store, kapi prints a notice that suggests `kapi store import`.
A bundle has no effect until a person imports it.

### Server sync {#terms-decided-on-a-server}

Reviewers often make terminology decisions on the server. A connected project
syncs its concepts with the server in both directions. Each sync compares
against a baseline recorded at the last pull:

- **Pull** writes the server's concepts and relations into the project's terms
  store. It deletes the ones the server removed since the baseline. A change
  this checkout has not pushed yet stays: the pull makes it again in the
  server's concept (`projector.TermsUnsent`), and a concept or relation the
  person removed is not written back. Where both changed the same field, a
  person [chooses](#changed-in-two-places). When pull
  received any changes, it records a context observation whose actor is the
  server's workspace. `kapi context log` can then show these changes apart from
  local work.
- **Push** reconciles local edits against the baseline. With no baseline,
  nothing shows that the project removed what it lacks, so the push removes
  nothing. Ordinary edits
  (definitions, notes, proposed terms, the removal of an ordinary term,
  ungoverned relations) apply directly.
  Governed edits are sent together as one change set on the reviewed path.
  They include a new or removed name of a rival, a change to do-not-translate, a
  new or removed `replaced-by` relation or a deleted concept. A change to a term's validity or
  competitor mark is no direct edit either, nor is one to the other forms of a
  forbidden term, a rival's name or a do-not-translate concept. Such a
  change is recorded in the project's context log, where the server applies it or
  leaves it waiting for review. The server rejects a push whose direct edits
  contain a governed change.
  The server records the proposal under the authenticated author and the
  project. A later push replaces only that author's open proposal from that
  project, and no client can set the origin that the server records.

Setting a term to *forbidden* or *preferred*, lifting a ban and removing
a forbidden or preferred term require review. A change from preferred to
approved keeps the term and is an ordinary transition. A term edit must
preserve its status. A status change contains both ends of the transition, and a
removal contains the status the author saw. The application checks
that starting status again before applying the operation. A mismatch
requires a fresh proposal.

The other forms of a forbidden term, of a rival's name and of the names that a
do-not-translate concept keeps are part of the rule. Adding, changing or removing
one requires review. The forms of any other term help to find it, and a change to
them is an ordinary edit. The order of forms makes no difference. Their case does,
as a rule can require the case a word is written in, and so does the case of
such a term itself or of a preferred one.

A rule-changing operation waits in its change set until somebody else approves it. A
new or removed rival's name and a change to where or when a term applies are such
operations. An operation that updates or removes a term, or removes a relation,
does not contain what it replaces. It can lift a rule, so it always waits for
approval. A change set of ordinary operations can be merged by its author.

A proposed concept, term or relation that the store meanwhile contains with other
content is a conflict too, so a second proposal never replaces what a first one
put in place. A proposal that changes a stored relation contains the content it
replaces, and is a conflict once the workspace contains anything else. Everyone
who wrote an operation of a proposal is its author for the review. Once the
proposal is applied, a concept's author is whoever wrote the operation that
gave it its words
([Context operations](context-operations.md#who-wrote-an-item)).

The application records the review. A status alone gives no evidence of
who approved it. An import can supply the status directly.

### A concept or a voice open in several places {#saved-by-field}

Several people can have one concept or one voice profile open on a server. A
save (`venue.FieldSave`) lists each field it changes, with its value when the
person opened the record and its new value. A term, a pattern, an
example or a persona is one entry of its field, and a change refers to that
entry and no other. The server writes the changes into the record as it is then,
in one write:

- A field that still has the value the person started from takes the new value.
  What others changed in the rest of the record stays.
- A field that already has the new value has nothing to write.
- A field that has any other value was changed by somebody else meanwhile. The
  server then writes none of the save and returns each such field, its value and
  the record as it is then (`venue.BothChanged`). The person decides.
  An entry added under a name the field has already is such a change too.

The server evaluates the record that results from the changes: whether the edit
is governed, and where the person may write. An edit that moves a rule to
another point is governed, as it is in a [shared
log](#governed-writes-in-a-shared-log). A save that takes a term out and adds
it again without its validity or its competitor mark is therefore a governed
edit, as is a new wording for a term that has one. A client sends as the starting value
what the person saw when they opened the record. If it reads the record again
and sends that value, the save writes over a change the person never saw.

### A concept or a voice changed in two places {#changed-in-two-places}

An operation that writes a concept or a voice profile to the log contains the
record after the write and the changes it made: each field, its value before and
its value now (`venue.FieldChange`). It marks a record that is new. The patterns
and the examples of a voice have an order. The change that adds one also records
the entry it was added in front of, so it gets the same place in every log. Where
that entry is gone, the added one goes to the end. An
operation with no changes, which a log can contain from before they were recorded,
replaces the whole record.

A fold reads the operations in the order of their ids and makes each change in
the record as the earlier operations left it (`projector.FoldTerms`,
`projector.FoldVoice`). The result depends on the operations alone. A checkout,
a server and a checkout that reads the log for the first time come to the same
record, in whatever order the operations reached them.

Two people who change different fields both keep what they wrote. When both
change one field, and neither had seen what the other wrote, one of them
chooses. `projector.OpenChoices` returns those fields, with both versions and
the operation behind each. The person who has not pushed yet is the one who is
asked:

- Until they choose, the later version applies in their checkout. `kapi status`
  and `kapi context review` list what is open.
- A push sends nothing while a choice is open. The other changes stay in the
  checkout and go with the next push.
- `kapi context review --choose <entry>` keeps one of the two versions. A new
  write of the field settles it with a third version. Both are operations like
  any other, so the next push takes them along, and nobody else is asked.
- An agent's write is a suggestion, and an agent cannot choose for a person.

A server makes the same comparison before it takes a push in, with the push as
one side and its own log as the other. Somebody can have saved after kapi read
the log. The server then rejects the push (`contextop.RefusedBothChanged`), and
kapi reads the log once more and shows both versions. A pushed record without
changes is accepted where it is new or changes nothing.

The changes of an operation agree with the record it writes: every value a
change leaves is in that record. A check, a review policy or a person that reads
the record therefore gets what a fold applies. A server rejects a pushed
operation that breaks this or whose content it cannot read, also where the
operation would be a suggestion (`projector.CheckWrite`). A log can still
contain a change of a kind that its reader does not support, for example one that a
newer kapi wrote. Such an operation replaces the whole record, as one with no
changes does. An operation whose content cannot be read at all is left out. In
both cases the read goes on, and the fold reports the operation.

A concept that applies in several projects is in the log of each, and so is
every voice profile. A save on the server records in each log the fields it
changes there. A push writes to the log of its own project, and admission
records what it changed in the other logs in the same transaction, as the
pusher's write. A pushed answer to a suggestion that is in several logs settles it
in all of them. A pusher who lacks the permission in one of those projects only
suggests the change, in the log of their own project, so no log has in force what
another has as a suggestion. Which projects a concept applies in, and what it is
related to, stay each log's own.

### Governed writes in a shared log {#governed-writes-in-a-shared-log}

A project that shares its context through a server also sends its terms
writes as log operations. The server compares the governed rules in force
across the workspace before and after each such operation. The rules are
forbidden, preferred and competitor terms, do-not-translate, `replaced-by`
relations and their removal. A deprecated term is ordinary.

A rule includes the point it applies at (its coordinates and its voice profile),
the texts it applies to and whether it fails a check. Moving a forbidden term to
one brand lifts the ban everywhere else, and moving it back bans the term there,
so both change a rule. Where an ordinary term applies is an ordinary edit.

An operation that changes a rule is governed, and its effect depends on the
permission of the pusher:

- A pusher without the permission to manage terms records it as a
  suggestion.
- A pusher with that permission records it as waiting for review. It takes
  effect when another member who may approve the change does so, or with the
  push where [no other member may](#an-owner-who-decides-alone).
- An operation that depends on a waiting one waits with it, and a decision
  that drops one drops both. A store write refers to the rule it applies, so
  the terms a keep writes wait with the keep and one approval settles both.

A write lands in each project where every concept it changes applies: a
concept's own write where the concept applies, a relation's where both of
its concepts do, and a widening in every project, since the widened concept
applies in all of them. The server checks the writer's permission in each of
those projects, and the write takes effect only when the writer may manage terms
in all of them. Otherwise all of it is recorded as a suggestion. In a workspace whose
terms keep no log, the server checks the same projects and rejects the write
instead. A write that lands in no project is rejected, since no project would
record it. In a workspace with no project, the server checks the permission in
the workspace.

An operation the server records for a member, such as the keep of a
suggestion, takes effect when it is admitted. When it changes one of these
rules, admission rejects it unless the member holds the review permission.

The other operations of the same push take effect when it lands. Settled
rules a checkout pushes again wait like any other change. A pushed operation
that removes the project from the workspace (`project.forget`) is rejected. The
server evaluates an operation when it arrives, so one it admitted under an
earlier rule stays in effect.

Approval is bound to what the reviewer saw. A client shows the difference a
waiting change makes and sends back the waiting operations and a digest of
that difference. The difference contains every term the change writes, with its
earlier content, whatever its standing: an approval can take the place of a word
that somebody retired since, which is an ordinary edit. The server marks a term
that a rule of the same change states in full, and a client leaves out only
those. The digest covers the marks. The server puts the change in force only
while both still match, and otherwise returns that the change is stale. The
difference of a pushed change is read after the direct edits of the same push,
so a push never makes its own change stale. An approval of a whole change-set
contains the digests of its changes in the same way. A keep or an approval
without a digest is rejected with the instruction to update the client. A tool's
token or a claim token never approves. A tool stays the author of what it wrote,
and the member who issued its token is recorded as the one it acted for.
Every self-review is audited.

Two members can send the same edit, each in a change-set of their own. An
approval of one can leave the other with nothing to review: every rule and
term in it is in force already. The server then closes the other change-set,
and a push proposes no change that would change nothing. A change-set that
still changes one rule stays open for its reviewer.

A member may approve a change when they hold the review permission and could
make all of it themselves: each waiting operation would take effect as their
own, and they decide each concept a change-set edits, as the concept is now and
as the edit leaves it, in every project it applies in. A concept nobody can find
counts as the whole workspace. Nobody approves or rejects a change-set with an
edit that the server cannot read or whose type is unknown to it, and its author
withdraws it. The server checks this in the transaction that records the
approval, on the change-set as it is then. A change-set takes no edit after it
is sent for review, so an approval covers what its reviewer read; one that is
sent back and edited needs a new approval.

A merge checks the approver again by the same rules, the review permission
included. When they left the workspace, review no longer, or no longer decide
one of the terms because it now applies elsewhere, nothing is merged and the
change-set waits for an approval again. The same happens when somebody edited
one of the terms since the approval. The error lists those terms, and from then
on the change-set shows what it does now. An approval of that merges it,
and what the other member decided in between gives way.

The owner of the workspace approves a change they wrote themselves only while no
other member may approve any edit of it. When another member may approve some of
the edits and nobody may approve the whole, the owner sends those edits as a
change of their own, and the page and the error list the terms of those edits.
The server records an approval by the owner alone as such. The page shows this
before the approval, and the activity and the audit log show it afterwards. A
member who may not approve a change is told who may: a member who manages these
terms, in the projects the reader may view.

A push that leaves governed changes waiting proposes them in the pusher's
one open change-set for the project, beside the governed edits of the
proposal above, and reports the terms and rules that wait and the change-set.
Every surface that shows a waiting change also shows the member who sent it. The
project's record of context changes counts the results of admission: an
operation in force under its own verb, one that waits as proposed. An approval
is one entry however many rules it settles, and it contains the member who
approved them and the members who proposed them. A later push replaces that
change-set or leaves it as it is. Its authors, for separation of duties, are
whoever opened it or wrote one of its operations, the member who sent each
change it releases, and the member a tool that opened it acted for. None of them
approves it, and an approval by one of them does not admit a merge, except the
owner's own where nobody else may approve any of it. The outcome of the
change-set applies to the waiting changes as follows:

- **Merge** puts them in force while they still change what the change-set
  proposed. A change-set whose changes moved is rejected as stale, and an
  unrelated approval elsewhere does not move them. The merge gate (the
  change-set's status, and an approval that separation of duties admits) is
  checked before anything is written, so a merge that fails it leaves every
  change waiting. A merge takes effect whole. When one of its edits would only
  be recorded as a suggestion of the member who merges, nothing is merged and the
  change-set stays as it was, for a member who manages all of its terms.
  A push sends a governed edit twice: as a write in the context log, and as an
  edit of the change-set, which the reviewer reads. The log puts it in force, in
  the projects its write reaches, and the change-set's own edit then writes
  nothing. The merge compares the two, and fails when the edit differs from the
  term as it is after the release. Before the release it checks the
  change-set's edits against the terms as they are, so a term that
  somebody else wrote or changed in the meantime is a conflict and stays theirs.
  A pushed edit contains no project, so it applies in the project it was pushed
  from. A term it adds applies there, beside the projects that have the term
  already. A term it deletes leaves that project and stays in the others,
  whoever pushed it, and leaves the workspace when no other project has it. A
  term of the whole workspace belongs to no single project, so its deletion
  takes it out of the workspace. The preview of a change-set compares each
  project's texts under the terms that apply in that project.
- **Approval elsewhere.** A change approved on its own, exactly as the
  change-set proposed it, counts as settled: a merge skips it and applies the
  rest. A change-set that contained only such changes is retired. One that contained
  others too is replaced, for its author, by a change-set that proposes what
  still waits.
- **Abandon or rejection** withdraws them: they stop waiting and remain
  suggestions nobody decided. A rejection settles the change as an approval
  does, so whoever may approve the whole change-set may reject it, and nobody
  else. They may abandon it too, and so may the member who wrote all of it. A
  draft that proposes no waiting change is open to everybody who manages terms.
  A change another open change-set also proposes stays waiting there. The
  checkout records the operations of a declined proposal and leaves them out of
  its next pushes until the edit they came from changes.
- **Answer elsewhere.** A member can answer the rule itself while a change
  to it waits. When they may approve that change, or sent it, the answer
  takes effect, the change is withdrawn, and the change-set that proposed it is
  retired or replaced as above. When they may not, the answer is recorded as a
  suggestion, the member is told whose change still waits, and the change
  stays with its reviewer. Admission applies this to every operation that
  ends a suggestion, recorded on the server or pushed: a keep, a drop, a
  withdrawal and a reset of the context. An operation is evaluated by its
  outcome: admission folds the log with the push in force and without it,
  and records as a suggestion what would close a suggestion that somebody
  else's waiting change is about.

The locks are taken in one order: the stream, then the workspace context,
then the projections. A merge is one transaction that takes the workspace
context lock and then the terms lock. The release of the waiting changes,
the terms rows they fold to, and the change-set's own operations all apply
in it, so either all of it takes effect or none of it does.

Archiving, restoring and deleting a project need the permission to manage
the project. So do the settings a push sends in a governance write; a
pusher without that permission records them as suggestions.

### An owner who decides alone {#an-owner-who-decides-alone}

The owner of a workspace decides their own work once while no other member may
approve it. What they push is in force with the push, and a change-set that they
wrote alone is approved and merged when they send it:

- **What counts as theirs.** A person decided it, by the actor that the
  operation records. An operation of an agent, of a tool or of somebody else,
  or one without an actor, waits for the owner, and it neither delays the
  owner's own operations nor takes effect with them. A decision and the write
  of the terms that applies it are settled together, and a decision that
  comes without its terms waits, since an approval writes them.
- **When the server checks this.** In the transaction that applies the change,
  for each operation. When the server cannot read whether another member may
  approve one, the operation waits.
- **What the owner may do still counts.** A token with narrower rights than its
  owner puts nothing in force that the token may not approve.
- **Nobody is asked about it again.** The log records what the owner decided
  alone, and Review leaves it out for every member. While the owner still
  decides alone, it also leaves out for them what they wrote by hand and is in
  use. Either lasts while the term or rule is as the owner left it. A change
  by an agent or by anybody else puts it in Review again.
- **When somebody joins who may approve it.** The next change waits for them.
  What is in force stays in force.

### Lookup and matching {#tiered-lookup-and-the-one-matcher}

A single-term lookup tries three tiers in order and returns the matches from
the first tier that has an eligible result:

1. **exact**: the term or a declared form, optionally case sensitive;
2. **normalized**: NFC, case-folded, whitespace-normalized;
3. **fuzzy**: Levenshtein distance over code points.

Concept, domain, status and validity filters apply before a tier is selected. A
project view supplies the eligible concept ids. Search, which the terms
browser uses, runs on a ranked full-text index.

To scan a passage for the declared terms it uses, kapi calls
`check.TermMatcher`. It is the single definition of what it means for a text to
use a term. The word-rule check, the do-not-translate check and the occurrence
index all use it. A word is therefore a hit for the whole gate or for none of
it. The matching rules are:

- a term matches under its text and every declared form;
- word boundaries are Unicode-aware, an underscore continues a word, scripts
  written without word separators take no boundary rule, and a multi-word term
  matches across any whitespace;
- a line break or a tab ends a word in every format, also where the format
  keeps it as markup, such as `<br>`;
- placeholders are syntax, so `{vessel}` contains no term;
- where two declared terms cover the same characters, the longer one is
  reported and the shorter one is suppressed. If a project declares
  `mooring_id` as a concept, those characters do not count as a use of
  `mooring`.

`term-check` reads the two sides of a translation differently. On the source
side it looks for the rule's term and its forms as whole words, and for English
also its regular inflections. A listed form adds to the inflections and never
replaces them, so a longer list never finds less. Only a term marked exact is
found by its list alone. The check treats program syntax such as inline code and command
lines as syntax, because code keeps its words in a translation. On the target
side the check passes if the text contains the preferred rendering, an
accepted term or a declared form. This lets compounds such as *kaiplassene*
pass. The rules for each side, and how a character reference is read,
are in the
[data model note](../../implementation/context/terminology-data-model.md#matching-a-text).

### Locating declared terms {#locating-declared-terms-one-pass-two-sources}

A term is declared in one of two places. The store contains the concepts
that people chose for the project. A caller can also supply its own rules: a
tool's `term_rules:`, a bound starter pack's terms, and the rules established
across the workspace. Two separate queries could give two different results
for one word.

`terms.Locate` queries both sources at once. It matches the caller's rule sets
and the store's concepts. It returns **occurrences**. Each occurrence contains
the matched text, the declaration that applies, the concept, and an anchor
into the block's runs. Store matches are deduplicated across candidate
languages, because a term recorded in both `en-GB` and `en` is one decision.

An occurrence records a **use** of a term. It is not a pass or fail result.
The pass reports every declared term it finds, including preferred ones. The
gate that consumes the occurrences determines which uses are violations. The
word-rule gate reports a competitor's name, a forbidden term and a retired
term. It reports them through the mapping that every check surface shares,
under the `terms` analyzer (rule `terms.vocabulary`). If the store did not
declare a finding's rule, the finding records the rule's source in
`metadata.from`. A rule set marked as suggested (candidates nobody has kept;
[Context operations](context-operations.md)) reports every hit and fails none.

### The terms gate {#the-terms-gate}

A concept can govern the wording in one language while another language
still awaits review. For each target language, use the preferred term for
drafting. If there is none, use the first approved, admitted or unmarked
term in store order. The check accepts any of those renderings and their
declared forms. A proposed, deprecated or forbidden target term can appear
in a search but cannot supply a rendering. With no usable target term, the
concept supplies no translation rule for that language. A do-not-translate
concept requires the source wording even when it has no target terms.

#### Regions of a language {#regions}

A term recorded for a language applies in its regions. For each side of a
translation, the rule uses the nearest language in which the concept has a
usable term: the region itself, then the language in its script, then the bare
language. For `fr-CA` these are `fr-CA` and `fr`. For `zh-TW` they are `zh-TW`,
`zh-Hant` and `zh`. A term of the region applies alone, so a region takes the
terms of its language only until it has one of its own.

- **A word to avoid** applies in the regions of its language too. A rendering of
  the language that is a word to avoid in the region is not required there.
- **Another script.** A language in another script supplies no term. The terms of
  `zh` are not required in `zh-TW`, and its words to avoid still apply.
- **Several concepts for one source term.** The concepts whose terms are in the
  nearest language apply, the target language first and then the source.
- **Two varieties of one language.** From `en` into `en-GB`, only a term recorded
  for `en-GB` is required. The terms of `en` are the original wording.

A term of a region never applies in the language or in another region.

A term that a region takes from its language goes into the prompt and the check.
It replaces no translation: one that was made without the term stays, and the
check reports it ([Freshness](freshness.md#words-of-the-language)).

#### Where the rules come from {#rule-sources}

Two sources of term rules apply to a translation. The first is the terms
bound at the location of its source: the project's store, or the `termstore:`
of the profile that governs the point, read as rules for the language. The
second is the `term_rules:` that `kapi.yaml` declares on flow steps and in tool
presets. The gate merges the two. A `kapi.yaml` rule replaces the stored rule for
the same term. The drafting step receives the project manifest's list, so the gate
checks the draft against the same rules that the model received.

A translation is also checked for the words to avoid in its own language. The
word-rule gate reads the forbidden, retired and competitor terms of the store at
the same location, with the same matching and the same severity as on a source
([Locating declared terms](#locating-declared-terms-one-pass-two-sources)). A
word to avoid in the source is reported on the source only. The finding on a
translation includes the language and has no position, because the position of a
finding is over the source. A rendering inside a word to avoid is not marked as
a use of the term: if *panier d'achat* is a word to avoid, its *panier* is no use
of *panier*. The word to avoid is the one finding, and the check for the required
rendering reports nothing more.

Every surface that checks terminology uses the merged set and the words to avoid:

- the ship gate;
- the loop checks behind `kapi status` and `kapi up`;
- `kapi check` with a target;
- the findings on a translation in Review
  ([Context-centric review](../surfaces/context-centric-review.md));
- the commit check of the change service
  ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md#governance-at-commit)).
  It rejects an edit only for a failing violation that the edit introduces.

A push sends the project manifest's rules as a `kapi.yaml`-owned setting
([the project model](project-model.md)). The server merges them with its own
concepts in the same way.

### Terms in generation {#terms-in-generation}

Terminology affects generation in two ways, with different strength:

- A string listed in a `kapi.yaml` or in `--dnt` is **masked**. The translate step
  replaces it with a sentinel before the text goes to the model, and restores it
  afterwards. A masked run translates one block per call, because a per-span
  sentinel cannot be tracked across a batched generation.
- A concept marked do-not-translate in the store is **instructed and
  checked**. The prompt lists it as a term to keep, and `term-check` fails a
  target that does not keep it verbatim. Concepts are instructed instead of
  masked, so that a store with a few product names does not force every run
  to one block per call.

Rules with a replacement are rendered as the renderings to use, limited to the
text of the call. Both projections are part of the context fingerprint
([Freshness and the composite ref](freshness.md)). Marking a concept
do-not-translate therefore makes the content it governs stale.

### Span facts {#span-facts-terms-entities-and-roles}

A located term is a **span fact**. It is an overlay on the block's runs
([the content model](../foundations/content-model.md)), stored apart from the
text and moved to the target by alignment. A named entity is also a span fact,
and so is a no-translate mark on a run. Terms never have a point of their own.
Governance resolves at the block's point
([Coordinates and governance](coordinates-and-governance.md#three-levels-point-span-facts-governance)),
and its rules may target span facts: a product name kept verbatim, or a
do-not-translate term kept as written.

The model also has **role** and **language** overlays. A role overlay marks a
span as a product name, a quotation, legal text, a citation or code. A
language overlay marks a span in another language. A governance rule may then
target a role ("product names are never translated", "legal text stays
verbatim"), and a check applies the span's own language rules. A
do-not-translate concept declares such a fact in the terms store, for every
text that uses the term. A role overlay declares it for one span, whatever
words the span contains.

The rule that targets them is a `keep_span` constraint on the voice profile
([Voice profiles](voice-profiles.md#voice-constraints-and-point-constraints)).

### Annotations {#annotations}

Three annotation types record terms on a block. Each is an overlay span whose
range is a run anchor, so an interface can highlight without detecting
boundaries again. `terms.Locate` converts a lookup's character range to an
anchor once, so two callers cannot convert it differently.

- **`term`**: a matched term with its concept id, target options, status, score
  and match type.
- **`term-candidate`**: a proposed term not yet in the store, for a reviewer to
  accept, reject or defer.
- **`entity`**: a named entity, with an optional do-not-translate flag.
  Entities feed content-memory generalization ([Content memory](content-memory.md)),
  redaction ([Redaction and clearance](redaction.md)), formatting hints and term-candidate
  discovery.

### Relations, validity and status {#relations-validity-and-status}

The store persists typed, directed relations between concepts from a
SKOS-aligned vocabulary (broader and narrower, part-of, related, replaced-by,
use-instead, exact and close match, competitor). The store rejects a write
unless the type is known and both concepts exist. Relations give the
interfaces a graph to browse without a separate graph database. They also
drive deprecation: a forbidden or deprecated term redirects through
*use-instead* or *replaced-by* to its replacement.

A term and a relation can each have an optional half-open
`[valid-from, valid-to)` window and free-form tags. Lookups take a scope: an
instant plus tags. A governing profile's window and the context graph's edges
use the same temporal model
([Coordinates and governance](coordinates-and-governance.md),
[The context store and graph](context-store-and-graph.md)). A query for *what
applied then* therefore works the same way everywhere.

The framework validates status changes and classifies which need review.
Every transition between known statuses is valid. Choosing a preferred
term, banning a term or lifting a ban is a governed change. A new concept
can make such a choice immediately. Removing a forbidden term lifts its
ban. Repeating a status makes no change.

For example, a German translator proposes *Warenkorb* for *shopping cart*.
Recording the proposal is ordinary. Making *Warenkorb* the preferred
German term calls for review. Moving it back to approved alone does not.
The rules of the application determine who can approve the change, and the
application records the decision. The [transition
rules](../../implementation/context/terminology-data-model.md#status-transitions)
also cover replacing a concept's terms in one write.

### Pipeline tools {#pipeline-tools}

The terminology tools are ordinary pipeline stages
([the tool system](../engine/tool-system.md)). `term-check`, `dnt-check`,
`term-extract` and `entity-extract` are registered tools. `term-lookup` and
`term-enforce` are library stages. The runner appends them after any
registered tool whose schema requires a terms store. Each tool's behaviour is
described in the
[data model note](../../implementation/context/terminology-data-model.md#pipeline-tools).

<PipelineDiagram
  caption="Terms annotate the source before reuse and drafting, and validate the target afterwards."
  stages={[
    { label: "Source", sub: "binding", role: "io" },
    { label: "entity-extract", sub: "model/NER", role: "annotate" },
    { label: "term-lookup", role: "annotate" },
    { label: "recycle", sub: "memory", role: "translate" },
    { label: "translate", role: "translate" },
    { label: "term-check", role: "qa" },
    { label: "Sink", sub: "binding · optional", role: "io" },
  ]}
/>

### The command surface {#the-command-surface}

`kapi terms` has the subcommands `import`, `export`, `lookup`, `search`,
`occurrences`, `stats`, `expand`, `validate` and `list`. For store operations such as
`kapi terms import` and `lookup`, select a named store with `--name`. A profile
binds a store by name with `profiles.<name>.termstore`. For the commands that
apply terms, such as `kapi check`, `kapi translate` and `kapi exec term-check`,
`--termstore` selects the store. Outside a project, `kapi terms` and these
commands use the `terms.db` of the current folder by default, and the commands
print that they use it. The `--terms` option of
`kapi exec dnt-check` lists strings to keep verbatim.
`kapi terms occurrences` reads the occurrence index in the block cache
([the context store and graph](context-store-and-graph.md)).

`kapi terms import` and `kapi store import` add to a store and remove nothing.
They join the contents of a terms file to the concepts in the store, and they
change a stored term only where the file contains that term in that language. The
result of `kapi terms import` counts the terms added, changed and left. A term
taken out of a file stays in the store until somebody retires it.

The project's own terms file, which `kapi store import` reads, also sets the
wording to use. Where it has a preferred term in a language, another term that the
concept preferred in that language becomes admitted.

## Consequences {#consequences}

- Terminology runs as ordinary pipeline stages, and its positions are
  run-anchored.
- One pass locates every declared term. The gates that use it therefore give
  the same result for whether a word is in use.
- One gate merges the store and `kapi.yaml`, so every surface applies the same
  rules to a text.
- There is one word list. A forbidden, competitor or retired term is set once,
  in the store, and every check reads it there.
- Terms are span facts. Governance at a point can target them, and a term
  never has a point of its own.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): where
  a terms store is bound.
- [The context store and graph](context-store-and-graph.md): where
  the store is kept and how occurrences are indexed.
- [Voice profiles](voice-profiles.md): the `TermRule` shape and the
  voice files that contain terms.
- [Content memory](content-memory.md): the term rules that apply to a fill.
- [Content model](../foundations/content-model.md): overlays and
  annotations.

## Implementation notes {#implementation-notes}

- [Terminology data model](../../implementation/context/terminology-data-model.md): the structs, matching, the gate, the tools and the commands.
