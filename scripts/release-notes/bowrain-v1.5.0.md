# Bowrain 1.5.0

_Changes since [`bowrain-v1.4.0`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.4.0)._

Bowrain 1.5.0 is the server-side companion to kapi 1.5.0. It contains the kapi-bowrain plugin, Bowrain Desktop and the server. A project's context now travels with `kapi pull`, `kapi push` and `kapi up`, and governed term rules wait for review on the server. Every route judges the caller on the project it acts on, with project roles, deny rules, token scopes and an agent session's grant. The server publishes translations to a content delivery bundle that builds read without signing in, and pull request previews run in overlay streams. The recipe owns a project's target languages, and git connectors reach repositories over https only.

## Breaking changes

### Server settings take neutral names

The plugin and Bowrain Desktop read the server from a recipe's `server:` block and from `KAPI_SERVER_TOKEN`, `KAPI_SERVER_URL`, `KAPI_SERVER_PROJECT_URL` and `KAPI_SERVER_CONFIG_DIR`. The `bowrain:` recipe key and the `BOWRAIN_*` variables are refused with the new name in the message. Everyone signs in again, because the sign-in moved to `<config>/kapi-server/` and new keychain entries. See the kapi 1.5.0 notes for the full table. ([#4608](https://github.com/neokapi/neokapi/pull/4608))

- kapi 1.5.0 refuses a plugin older than 1.5.0-rc9 in a project with a `server:` block. Upgrade kapi and the plugin together. ([#4679](https://github.com/neokapi/neokapi/pull/4679))
- `kapi pull --collection` needs the 1.5.0 plugin. kapi refuses the flag with an earlier plugin, which would pull every collection. ([#4866](https://github.com/neokapi/neokapi/pull/4866))

### `kapi share` is retired

`kapi init --server` connects a project, and the `server:` block alone decides where its context is kept. A recipe with a `context:` block no longer loads. `kapi pull`, `kapi push` and `kapi up` read and send the project's context, so a CI job no longer needs `kapi context sync` around `kapi up`. ([#4777](https://github.com/neokapi/neokapi/pull/4777), [#4687](https://github.com/neokapi/neokapi/pull/4687))

<!--
  Pending before GA: #4618 stage 3 renames the wire values `converged`,
  `convergence.run.*`, `server.converge` and the `venue` fields. Add them
  here when that pull request merges, or leave the vocabulary for 1.6.0.
-->

### The recipe owns target languages

A push sets the project's target languages from the recipe's `target_languages`, beside `converge`, `frozen_languages` and the term rules. A recipe that declares none leaves the server's list as it is. Turning a language on or off in the web app records a change to the recipe and applies it at once, and the next pull writes it into `kapi.yaml`. The last target language cannot be turned off. The project settings route (`PUT /:ws/:id` with `target_languages`) still writes the list, and the next push from the recipe replaces it. ([#4868](https://github.com/neokapi/neokapi/pull/4868), [#4794](https://github.com/neokapi/neokapi/pull/4794))

A push from CI that changes the recipe needs the full git history (`fetch-depth: 0`). From a one-commit checkout, the push reports that `kapi.yaml` does not hold the server's governance and sends nothing.

### Git connectors use https only

The git connector, which forge delivery and the context scan use, reaches repositories over https on public addresses. ([#4837](https://github.com/neokapi/neokapi/pull/4837))

- A saved connector with an ssh, `git://` or scp-like (`git@host:path`) repository URL fails when it is built. The message says that the git connector reaches repositories over https only. Change its URL to the https form.
- A repository URL that names or resolves to a loopback, private or link-local address is refused before git runs. A redirect is refused.
- A forge URL with a port other than the scheme's default reaches the forge's API on that port. A GitHub App connector refuses a URL with a port. ([#4830](https://github.com/neokapi/neokapi/pull/4830))

### Runs apply more checks

- The checks in a run fail a translation that breaks a recipe term rule, unless the rule is marked `advisory: true`. A run that converged before can park on `checks_failing`. The review deck classifies each translation with the checks bound at its item's collection, so its counts match the run's. Each deck classifies its translations once more after the upgrade. ([#4863](https://github.com/neokapi/neokapi/pull/4863))
- A target that drops or changes a code span fails `placeholder.protected-text`. A target drafted by a model or a machine translation provider is drafted again. A person's translation is reported. ([#4786](https://github.com/neokapi/neokapi/pull/4786))

### Governed term rules wait for review

- A preferred, forbidden or competitor term that a push writes waits for another member's review, also when the pusher manages terms. The owner of a workspace with no other member approves their own, recorded as a self-review. Rules in effect before the upgrade stay in effect. ([#4750](https://github.com/neokapi/neokapi/pull/4750), [#4642](https://github.com/neokapi/neokapi/pull/4642))
- One change-set per author and project holds what waits. A merge checks its status, an approval and separation of duties before it writes, then applies everything or nothing. A change that moved since the approval answers 409. ([#4750](https://github.com/neokapi/neokapi/pull/4750))
- Keeping a suggestion that changes a governed rule needs the review permission as well as the permission to manage terms. Only the author, the member a tool acted for, or a reviewer may abandon a change-set that holds waiting changes. ([#4750](https://github.com/neokapi/neokapi/pull/4750))
- A term status change names the status it starts from, and a stale one answers 409. Removing a preferred or forbidden term goes through review. ([#4645](https://github.com/neokapi/neokapi/pull/4645), [#4666](https://github.com/neokapi/neokapi/pull/4666))
- When corrections of a voice profile reach the threshold, the word rule they suggest is proposed for review instead of taking effect. The correction response field `auto_promoted` is replaced by `proposed`. ([#4768](https://github.com/neokapi/neokapi/pull/4768))
- An older mobile app that approves a waiting change gets 428 with the instruction to update the app.

### Ownership and roles

- Only an owner makes or changes an owner, on every path that sets a workspace role. An admin gets 403 `owner_only`. A change that would leave a workspace with no owner answers 409 `last_owner`. ([#4766](https://github.com/neokapi/neokapi/pull/4766))
- A role template or role override grants only permissions its author holds. A deny rule names a project of its own workspace. ([#4758](https://github.com/neokapi/neokapi/pull/4758))
- An API token mints only scopes it carries itself, and an agent session mints only scopes within its grant. ([#4760](https://github.com/neokapi/neokapi/pull/4760))

### API clients

- gRPC calls apply the permissions of the matching REST routes. `CreateProject` requires the new `workspace_id` field when the server authenticates callers, and no longer accepts `properties`. A member without the permission receives `PERMISSION_DENIED`; a caller outside the workspace receives `NOT_FOUND`. ([#4698](https://github.com/neokapi/neokapi/pull/4698))
- Asset and variant uploads need a client that sends the content's SHA-256. On a server whose blob store signs uploads, an upload request without it answers 426 with an instruction to upgrade kapi and the bowrain plugin. Registering an asset needs its blob to be stored, and answers 409 otherwise. ([#4753](https://github.com/neokapi/neokapi/pull/4753), [#4764](https://github.com/neokapi/neokapi/pull/4764))
- A push granted before the upgrade and committed after it answers "chunk not found". Push again. ([#4767](https://github.com/neokapi/neokapi/pull/4767))
- An API token works only in the workspace it was created in. In another workspace, the workspace and its projects answer 404. Create one token per workspace. ([#4797](https://github.com/neokapi/neokapi/pull/4797))
- A token scope that names a project (`project:<id>:<action>`) grants on that project only. A project none of a token's scopes reach answers 404 and is left out of the project list. ([#4779](https://github.com/neokapi/neokapi/pull/4779))
- Restoring a project to a point in time moved to `POST /:id/restore-to-point`. `POST /:id/restore` unarchives a project. ([#4800](https://github.com/neokapi/neokapi/pull/4800))
- Saving or testing a provider configuration answers 400 for an empty or unknown `provider_type`, and for `demo` and `claude-code`. An unknown provider no longer falls back to a canned provider: an AI request or a job that names one fails with the reason. ([#4801](https://github.com/neokapi/neokapi/pull/4801), [#4802](https://github.com/neokapi/neokapi/pull/4802))
- A missing resource answers 404 with a generic message, and a store failure answers 500 with no database text in the body. A missing stream or tag answers 404, and a connector transfer without a project answers 400. ([#4796](https://github.com/neokapi/neokapi/pull/4796), [#4791](https://github.com/neokapi/neokapi/pull/4791))
- A project membership or group binding whose stored language or coordinate scope does not parse answers 403 `permissions_scope_unreadable` until an admin repairs it. ([#4778](https://github.com/neokapi/neokapi/pull/4778))
- A flow run and every other tool job store their drafts at `translated` at most and keep approved translations. `run_flow` reports `approved_kept`. A redraft of an approved translation needs the review permission for its language. ([#4775](https://github.com/neokapi/neokapi/pull/4775))
- The `auto_translate_new_locale` automation action is retired. An added target language is drafted by the update loop. ([#4543](https://github.com/neokapi/neokapi/pull/4543))

## Permissions

Each route below judges the caller on the project or workspace it acts on. A record of another project or workspace answers 404, as an id that does not exist does. A permissions read that fails grants nothing and answers 503.

- Workspace routes (members, invitations, roles, groups, deny rules, role overrides, separation of duties, tokens) check the caller's resolved workspace permissions. A member sees the governance rows they may read. ([#4760](https://github.com/neokapi/neokapi/pull/4760), [#4762](https://github.com/neokapi/neokapi/pull/4762), [#4733](https://github.com/neokapi/neokapi/pull/4733))
- Concepts limited to projects, content-memory entries and content walks (blast radius, concept projects) include only projects the caller may view. A concept write is judged on every project the concept applies in. ([#4759](https://github.com/neokapi/neokapi/pull/4759), [#4757](https://github.com/neokapi/neokapi/pull/4757), [#4739](https://github.com/neokapi/neokapi/pull/4739), [#4742](https://github.com/neokapi/neokapi/pull/4742), [#4769](https://github.com/neokapi/neokapi/pull/4769))
- Review-queue items, automation rules, runs and tasks, asset variants, recipe changes and push status are read and written only within their own project. ([#4732](https://github.com/neokapi/neokapi/pull/4732), [#4737](https://github.com/neokapi/neokapi/pull/4737), [#4738](https://github.com/neokapi/neokapi/pull/4738), [#4747](https://github.com/neokapi/neokapi/pull/4747), [#4680](https://github.com/neokapi/neokapi/pull/4680))
- A translation job needs the translate permission on its project in its language. Starting or stopping a pilot needs `manage_terms` on the pilot's project. Evaluating a voice rule needs view permission on the project, and a voice correction names a profile of the workspace. ([#4730](https://github.com/neokapi/neokapi/pull/4730), [#4743](https://github.com/neokapi/neokapi/pull/4743), [#4746](https://github.com/neokapi/neokapi/pull/4746), [#4749](https://github.com/neokapi/neokapi/pull/4749))
- Every REST route that returns a block's text, its translations or a diff of them needs `view_content`. ([#4792](https://github.com/neokapi/neokapi/pull/4792))
- MCP tools, resources and prompts ask for the permissions of the matching REST routes, and a tool's writes in `run_flow` are held to the caller's permissions (`blocks_left_out`). ([#4785](https://github.com/neokapi/neokapi/pull/4785))
- A request for a source review reaches only members who hold `edit_source` and `view_content` on the project after deny rules. ([#4782](https://github.com/neokapi/neokapi/pull/4782))
- Every use of a connector needs `manage_connectors` on the project it is bound to and on the project the request names. ([#4703](https://github.com/neokapi/neokapi/pull/4703), [#4701](https://github.com/neokapi/neokapi/pull/4701))
- A project's event stream opens only for a project the caller can view, and each event reaches only clients of its own workspace. ([#4735](https://github.com/neokapi/neokapi/pull/4735), [#4741](https://github.com/neokapi/neokapi/pull/4741))
- A Bravo conversation, its messages and its tool calls are reached only by the member who started it, in its workspace. ([#4744](https://github.com/neokapi/neokapi/pull/4744))
- An anonymous project is created before its claim token, and a failed request leaves neither behind. ([#4763](https://github.com/neokapi/neokapi/pull/4763))

## Pushes and review

- The review check on a push compares an approval with the wording, file, variant and source the server holds. Each tone and channel variant is reviewed on its own. ([#4685](https://github.com/neokapi/neokapi/pull/4685), [#4686](https://github.com/neokapi/neokapi/pull/4686))
- A verdict recorded after a checkout last read stands against its push. A file that moves keeps its approvals and the record of who wrote its translations. ([#4740](https://github.com/neokapi/neokapi/pull/4740), [#4697](https://github.com/neokapi/neokapi/pull/4697))
- A push that read no file under a pattern removes nothing under it. An item whose source file is gone is retired with its translations kept. ([#4670](https://github.com/neokapi/neokapi/pull/4670), [#4684](https://github.com/neokapi/neokapi/pull/4684))
- Bilingual files uploaded in the editor and content a connector fetches follow the review rules of a push: a status in the file is never a verdict. ([#4774](https://github.com/neokapi/neokapi/pull/4774))
- Under a policy that blocks approving your own work, the writer of a translation cannot approve the same wording after a push copies it into another file. ([#4772](https://github.com/neokapi/neokapi/pull/4772))
- An approval of a translation that an agent, a model or a tool wrote for a member is recorded as a self-review. Under a warn or block policy, a peer's approval is still needed. ([#4799](https://github.com/neokapi/neokapi/pull/4799))
- Each author holds one open proposal of pushed terms per project. ([#4700](https://github.com/neokapi/neokapi/pull/4700))
- A refused push carries a stable `code` (`content_model_newer`, `source_language_mismatch`, `preview_target`). A throttled push or client gets a `message`, a `reference` and `retry_after_seconds`, and a throttled push gets `Retry-After`. ([#4807](https://github.com/neokapi/neokapi/pull/4807), [#4806](https://github.com/neokapi/neokapi/pull/4806))
- A pushed block is matched to its stored row by its key, on the push's transaction, so an edit made on the server during a push is seen. A push takes its stream's lock first, and a review or a save waits for a push for a bounded time. ([#4770](https://github.com/neokapi/neokapi/pull/4770), [#4729](https://github.com/neokapi/neokapi/pull/4729), [#4731](https://github.com/neokapi/neokapi/pull/4731))

## Runs

- A push to a project that converges manually records the items it changed, and the next run derives those items alone. ([#4860](https://github.com/neokapi/neokapi/pull/4860))
- A run drafts a model's translation that fails the checks once more, with the failing check and its finding, once per source revision. A redraft that fails again waits for review on its own, and the run parks on `checks_failing`. A translation a person, an agent or the content memory wrote is not redrafted. ([#4909](https://github.com/neokapi/neokapi/pull/4909))
- A canceled run stops and leaves the work it read owed, so the next run derives the same items. ([#4862](https://github.com/neokapi/neokapi/pull/4862))
- A run that parks after its drafts changed a target delivers the stream. The delivery bar keeps failing translations out of the bundle. ([#4814](https://github.com/neokapi/neokapi/pull/4814))
- A run reports the blocks it drafted with AI, the blocks it recycled and the targets the store already held, apart. ([#4813](https://github.com/neokapi/neokapi/pull/4813))
- A block with no text to translate is owed no draft. A block of inline codes alone keeps its source as its translation. ([#4812](https://github.com/neokapi/neokapi/pull/4812), [#4845](https://github.com/neokapi/neokapi/pull/4845))
- The translation worker checks the workspace's credits before each chunk on the platform's AI account. On an empty balance it keeps what it drafted and holds the rest until credits are added. When one job of a push is refused by the AI service or its quota, the other jobs recycle their content-memory matches before they stop. ([#4804](https://github.com/neokapi/neokapi/pull/4804), [#4844](https://github.com/neokapi/neokapi/pull/4844))
- A provider's `Retry-After` pauses the provider key for that time. A queued job whose message went missing runs within seconds. ([#4811](https://github.com/neokapi/neokapi/pull/4811), [#4838](https://github.com/neokapi/neokapi/pull/4838))
- AI translation gives back every byte a reader marks as kept as written, in batched and single requests. ([#4781](https://github.com/neokapi/neokapi/pull/4781))
- A panic in the worker or in the server's background work is logged with its stack and ends only that round. ([#4696](https://github.com/neokapi/neokapi/pull/4696), [#4793](https://github.com/neokapi/neokapi/pull/4793))
- A function timeout names the CPU time the invocation got beside its wall-clock time. The function runner accepts the previous token while its token rotates (`BOWRAIN_FUNCTIONS_RUNNER_TOKEN_PREVIOUS`). ([#4858](https://github.com/neokapi/neokapi/pull/4858), [#4798](https://github.com/neokapi/neokapi/pull/4798))
- The runs page labels every run trigger and shows a preview held because drafting is off. The mobile feed names a run that waits for a person or for the AI service. ([#4873](https://github.com/neokapi/neokapi/pull/4873), [#4835](https://github.com/neokapi/neokapi/pull/4835), [#4818](https://github.com/neokapi/neokapi/pull/4818))

## Delivery and previews

- A frozen language (`defaults.frozen_languages`) is published from the translations the server holds, under its delivery bar, and its manifest entry carries `"frozen": true`. ([#4794](https://github.com/neokapi/neokapi/pull/4794))

- The server publishes approved translations to a content delivery bundle on the CDN, also from a private workspace, and builds read it with `kapi pull --bundle`. A manual run that translates the whole stream requests a publication. ([#4558](https://github.com/neokapi/neokapi/pull/4558), [#4597](https://github.com/neokapi/neokapi/pull/4597), [#4708](https://github.com/neokapi/neokapi/pull/4708))
- Pull request previews push into overlay streams that store only what they change. An overlay shows its state as a check on the pull request, closes with the pull request or after 14 days idle, and drafts with AI once the pull request opts in. ([#4494](https://github.com/neokapi/neokapi/pull/4494), [#4522](https://github.com/neokapi/neokapi/pull/4522), [#4523](https://github.com/neokapi/neokapi/pull/4523), [#4524](https://github.com/neokapi/neokapi/pull/4524), [#4525](https://github.com/neokapi/neokapi/pull/4525))
- AI translations record the prompt contract they were made with. Reuse is keyed on it, a newer contract asks before translating again, and `--redraft` is honoured on the server. ([#4541](https://github.com/neokapi/neokapi/pull/4541), [#4546](https://github.com/neokapi/neokapi/pull/4546), [#4555](https://github.com/neokapi/neokapi/pull/4555), [#4599](https://github.com/neokapi/neokapi/pull/4599))
- Work is held on credits, quota and an AI outage, and released in one step. Free simulated providers are not metered against the AI quota, and Ollama is. ([#4431](https://github.com/neokapi/neokapi/pull/4431), [#4712](https://github.com/neokapi/neokapi/pull/4712), [#4609](https://github.com/neokapi/neokapi/pull/4609), [#4621](https://github.com/neokapi/neokapi/pull/4621))

## Installation

**Homebrew (kapi and the bowrain plugin):**
```
brew install neokapi/tap/bowrain-cli
```

**Homebrew (Bowrain Desktop, macOS):**
```
brew install --cask neokapi/tap/bowrain
```

**Into an existing kapi install:**
```
kapi plugin install bowrain
```

The kapi CLI and Kapi Desktop are released separately, under the tag `v1.5.0`. To follow the beta channel, install `neokapi/tap/bowrain-cli-beta` or the `neokapi/tap/bowrain@beta` cask instead.

Server images are published as `ghcr.io/neokapi/bowrain-server:1.5.0`, `ghcr.io/neokapi/bowrain-worker:1.5.0`, `ghcr.io/neokapi/bowrain-web:1.5.0` and `ghcr.io/neokapi/bowrain-keycloak:1.5.0`.

Plugin archives for macOS, Linux and Windows, each with a signature bundle (`.sigstore.json`), and Bowrain Desktop for macOS and Linux are attached below. Verify a download against `checksums.txt`. The signed Windows build of Bowrain Desktop is added to this release after it is published.
