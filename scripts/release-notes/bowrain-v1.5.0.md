# Bowrain 1.5.0

_Changes since [`bowrain-v1.4.0`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.4.0)._

Bowrain 1.5.0 shows your team its content and the decisions behind it, on the web and on the phone. **Home** says what needs you and what changed. You read, edit and approve a text in its document. You see why a rule applies, and what a change would affect before you make it. Work that has to wait says what it waits for.

If you run a server of your own, read **How to upgrade** first. If you use kapi with Bowrain, the names of some settings have changed too: see the [kapi 1.5.0 notes](https://github.com/neokapi/neokapi/releases/tag/v1.5.0).

## What your team can do now

### See what needs you on Home

The web app has four places, **Home**, **Review**, **Content** and **Context**, with **Settings** beside them. You pick a project once, and the choice stays as you move between them. ([#5021](https://github.com/neokapi/neokapi/pull/5021), [#5330](https://github.com/neokapi/neokapi/pull/5330))

- **Needs you** has a row for each kind of entry in Review, with its number. It also names the work whose AI drafting is paused, with the reason and the button that helps.
- **What changed** shows the text or the rule itself. A push shows up to three of its texts with each change marked, and an entry about a text opens it in its document. ([#5364](https://github.com/neokapi/neokapi/pull/5364))
- A decision about a term or a voice says what it led to, such as "42 texts checked, 9 drafted again, 3 wait for you". A click on a number lists the texts. ([#5347](https://github.com/neokapi/neokapi/pull/5347))
- **Languages** shows how much is approved, waits for you or fails a check in a project, and **Run now** drafts the rest. ([#5383](https://github.com/neokapi/neokapi/pull/5383))

### Read, edit and approve a text on its page

A document opens as a page with the whole text and its own layout, in the original or in any of its languages. Word, PowerPoint, HTML and e-books keep their alignment, colors and text sizes, and a workbook is shown as its sheets. ([#5067](https://github.com/neokapi/neokapi/pull/5067), [#5233](https://github.com/neokapi/neokapi/pull/5233), [#5243](https://github.com/neokapi/neokapi/pull/5243), [#5248](https://github.com/neokapi/neokapi/pull/5248), [#5263](https://github.com/neokapi/neokapi/pull/5263))

- Edit a text where it stands, approve or reject its translation, and leave a note. **Reject** asks what is wrong, and the next draft is written with your answer. ([#5156](https://github.com/neokapi/neokapi/pull/5156), [#5162](https://github.com/neokapi/neokapi/pull/5162))
- Beside the text you see the rules that apply, its earlier versions and the other languages. **Restore** brings an earlier version back. ([#5193](https://github.com/neokapi/neokapi/pull/5193))
- Select words of the original to add a term, or to mark a name **Do not translate**. ([#5209](https://github.com/neokapi/neokapi/pull/5209))
- **Download translation** gives you an uploaded document in the language you picked. ([#5327](https://github.com/neokapi/neokapi/pull/5327))
- **Copy link** gives a teammate a link to one text, or to the words you selected. ([#5112](https://github.com/neokapi/neokapi/pull/5112))

### Decide everything in Review

**Review** lists all that waits for you: changes to terms, suggestions, source texts and translations. An item opens in its document with the buttons above it. The card of a term shows what it would add, change or remove, and **Keep** does what the card shows. If the term has changed in between, you see it again as it is now. ([#5091](https://github.com/neokapi/neokapi/pull/5091), [#5045](https://github.com/neokapi/neokapi/pull/5045), [#5201](https://github.com/neokapi/neokapi/pull/5201), [#5235](https://github.com/neokapi/neokapi/pull/5235))

### Decide on the phone

The phone app has the same places as the web app. Under **Review** you keep, edit or drop a suggestion, and approve or reject a translation. **Content** opens a document at the text you came for, with terms, findings and decisions marked on their words. ([#4188](https://github.com/neokapi/neokapi/pull/4188), [#5169](https://github.com/neokapi/neokapi/pull/5169), [#5345](https://github.com/neokapi/neokapi/pull/5345), [#5360](https://github.com/neokapi/neokapi/pull/5360))

### See why a rule applies, and what a change would affect

**Context → Explore** shows a map of your content by product, channel, collection or file, on the web and on the phone. ([#4069](https://github.com/neokapi/neokapi/pull/4069), [#4070](https://github.com/neokapi/neokapi/pull/4070), [#4085](https://github.com/neokapi/neokapi/pull/4085), [#4087](https://github.com/neokapi/neokapi/pull/4087), [#4164](https://github.com/neokapi/neokapi/pull/4164), [#4165](https://github.com/neokapi/neokapi/pull/4165), [#4174](https://github.com/neokapi/neokapi/pull/4174), [#4182](https://github.com/neokapi/neokapi/pull/4182))

- Open a text to see the voice and the terms that apply to it, where each one was set, and the decisions made about it.
- Try a change, such as a new term rule, and see what it would affect.
- Every text on Explore and in the audit log leads to its place in the document. ([#5400](https://github.com/neokapi/neokapi/pull/5400))
- So do the decisions listed in the phone app, and each text under **What this touches**. ([#5411](https://github.com/neokapi/neokapi/pull/5411))
- Pin a collection to keep it at hand for the whole team. ([#4093](https://github.com/neokapi/neokapi/pull/4093), [#4226](https://github.com/neokapi/neokapi/pull/4226))

### Change terms and voices together

A term edited under **Context → Terms** becomes a change that another member sees, with each text it affects, before deciding. When two people change different parts of a term or a voice, both changes stay. When they change the same part, the second save writes nothing, names the part and keeps what was typed. ([#5007](https://github.com/neokapi/neokapi/pull/5007), [#5209](https://github.com/neokapi/neokapi/pull/5209), [#5226](https://github.com/neokapi/neokapi/pull/5226), [#5253](https://github.com/neokapi/neokapi/pull/5253))

When you own a workspace and nobody else in it may approve, you decide once: your own change takes effect as you send it. What an agent suggests still waits for you. As soon as another member may approve, the next change waits for them. ([#5404](https://github.com/neokapi/neokapi/pull/5404))

### Know what a project waits for

- Bowrain checks the source texts of a project by itself, after each push and when a term or a voice rule changes, also in a project without a voice. **Check again** in the review plan checks every document once more. ([#5372](https://github.com/neokapi/neokapi/pull/5372), [#5398](https://github.com/neokapi/neokapi/pull/5398))
- Work is held when credits run out, a limit is reached or the AI service is down, and it goes on when the cause is gone. ([#4345](https://github.com/neokapi/neokapi/pull/4345), [#4431](https://github.com/neokapi/neokapi/pull/4431), [#4950](https://github.com/neokapi/neokapi/pull/4950), [#4963](https://github.com/neokapi/neokapi/pull/4963))
- The page of a run has a row for each language, with what it drafted with AI, what it recycled, and links to the documents. ([#5393](https://github.com/neokapi/neokapi/pull/5393))
- A draft that fails a check is written once more with the finding in the prompt. If it fails again, it waits for a person. ([#4909](https://github.com/neokapi/neokapi/pull/4909))
- A task closes by itself when nothing waits any more. ([#5374](https://github.com/neokapi/neokapi/pull/5374))

### Find a word to avoid before anybody translates it

A source text that has a forbidden word or fails a rule of the voice isn't translated until somebody corrects the text or the rule. Home names the documents under **Drafting waits for the source text**, with a link to each. Then the next run translates the text. The word counts once, on the source text, and no longer fails each translation of it. ([#5420](https://github.com/neokapi/neokapi/pull/5420))

### Keep a source text corrected in Bowrain

When somebody corrects a source text in Bowrain, a push of the older text from the file no longer replaces it. When the file has changed too, Review shows both texts, and a person picks one or writes another. ([#5096](https://github.com/neokapi/neokapi/pull/5096), [#5110](https://github.com/neokapi/neokapi/pull/5110))

### See a pull request's effect on content

With the GitHub App connected, a pull request gets a check that says which content it changes and how much of it each language already has. The report lists the first 20 texts, with a link to each. `kapi push --preview` in the CI job gives the pull request a preview of its own. ([#4344](https://github.com/neokapi/neokapi/pull/4344), [#5319](https://github.com/neokapi/neokapi/pull/5319), [#4494](https://github.com/neokapi/neokapi/pull/4494), [#4522](https://github.com/neokapi/neokapi/pull/4522), [#4524](https://github.com/neokapi/neokapi/pull/4524))

### Work on a stream and compare it

**Compare with main** lists each text and each translation that reads differently, by document, with both wordings and a link to its place. ([#5405](https://github.com/neokapi/neokapi/pull/5405))

A stream starts with everything `main` has, including notes and decisions, and a merge keeps the history, notes and decisions of `main`. The limits, rules and collections of `main` hold on every stream. ([#5371](https://github.com/neokapi/neokapi/pull/5371), [#5380](https://github.com/neokapi/neokapi/pull/5380))

### Publish translations to your builds

A project can publish its approved translations to a delivery address, and a build reads them with `kapi pull --bundle` without calling the server. `kapi stream tag` marks a release. A frozen language is still published, and no longer drafted. ([#4558](https://github.com/neokapi/neokapi/pull/4558), [#4597](https://github.com/neokapi/neokapi/pull/4597), [#4421](https://github.com/neokapi/neokapi/pull/4421), [#4794](https://github.com/neokapi/neokapi/pull/4794))

### See what an agent wrote for a member

Work an agent did for you is shown as yours, with the agent as co-author. A filter in Review shows only co-authored work or only your own. ([#4277](https://github.com/neokapi/neokapi/pull/4277), [#4282](https://github.com/neokapi/neokapi/pull/4282), [#4285](https://github.com/neokapi/neokapi/pull/4285), [#4286](https://github.com/neokapi/neokapi/pull/4286), [#4287](https://github.com/neokapi/neokapi/pull/4287), [#4300](https://github.com/neokapi/neokapi/pull/4300), [#4268](https://github.com/neokapi/neokapi/pull/4268))

### Choose your emails, and change your handle

Your user settings have a switch for each kind of email, and a digest that goes out once a day or once a week when you choose it. **Change handle** changes the address of your personal workspace, and the old address stays reserved for you for 30 days. ([#5184](https://github.com/neokapi/neokapi/pull/5184), [#5189](https://github.com/neokapi/neokapi/pull/5189), [#5200](https://github.com/neokapi/neokapi/pull/5200))

## Known limits

- `kapi push` doesn't send a correction somebody made in a file to a translation that Bowrain already has. Make the correction in Bowrain. Until then, `kapi pull` leaves the correction in the file. ([#5415](https://github.com/neokapi/neokapi/pull/5415))
- A file you uploaded in the web app that went through a stream before this update can show its texts in the wrong order. Upload it again.

## What breaks, and what to do

### Pages and settings that moved or are gone

- **Activity, Tasks, Runs and Languages** are no longer pages of the web app. Home holds what changed, how far each language is, and **Run now**. A run opens from Home, and old addresses lead to Home or Review. Nobody creates a task by hand or gives one a due date any more. ([#5383](https://github.com/neokapi/neokapi/pull/5383), [#5399](https://github.com/neokapi/neokapi/pull/5399))
- **The old overview** with its counts, the voice score and **Run on everything**, and the summary above a project's files. **Content** counts for each document. ([#5330](https://github.com/neokapi/neokapi/pull/5330), [#5187](https://github.com/neokapi/neokapi/pull/5187))
- **The voice dashboard** is the page **Compliance** now, with the score of each project, and of one project by part and over time. ([#5383](https://github.com/neokapi/neokapi/pull/5383))
- **Mode** and **Source review gate** in the project settings. They had no effect. To hold translations until the original is approved, write `translate_after: established` under `defaults:` in `kapi.yaml`. ([#5401](https://github.com/neokapi/neokapi/pull/5401))
- **@bravo**, the chat assistant, with its API and its `BOWRAIN_AGENT_*` variables. Your own agent can work through the MCP server. ([#4991](https://github.com/neokapi/neokapi/pull/4991))
- **Offline editing in Bowrain Desktop.** The app shows the same workspace as the browser and needs a connection. ([#4353](https://github.com/neokapi/neokapi/pull/4353), [#4369](https://github.com/neokapi/neokapi/pull/4369))
- **Publish for a connector.** It sent the source text back and never a translation. A repository still gets its translations as a pull request. ([#5155](https://github.com/neokapi/neokapi/pull/5155))
- **Public, Shared and Private for a stream.** Everyone who can open the project can open its streams, as before. ([#5132](https://github.com/neokapi/neokapi/pull/5132), [#5240](https://github.com/neokapi/neokapi/pull/5240))
- **Experiments**, **locale demand** and the **Pulse** status app. ([#5007](https://github.com/neokapi/neokapi/pull/5007), [#5010](https://github.com/neokapi/neokapi/pull/5010), [#4926](https://github.com/neokapi/neokapi/pull/4926), [#4944](https://github.com/neokapi/neokapi/pull/4944))

### Checks decide more

- **A source text that fails a rule isn't translated.** A project with many such texts drafts less after the update, until the texts or the rules are corrected. The translations it has stay. A rule that is only suggested or advisory holds nothing back, and neither does `translate_after: none`. ([#5420](https://github.com/neokapi/neokapi/pull/5420))
- **Bowrain fails what `kapi check` fails**: a translation that lost a placeholder, breaks a term rule or a required pattern, or repeats its source. After the upgrade it checks every translation again, and a language can go from Translated to Pending for texts nobody touched. Approve a name that is right as it is, or keep it as a term that stays the same in every language. ([#4863](https://github.com/neokapi/neokapi/pull/4863), [#4786](https://github.com/neokapi/neokapi/pull/4786), [#5249](https://github.com/neokapi/neokapi/pull/5249), [#5337](https://github.com/neokapi/neokapi/pull/5337))
- **Source texts are checked against the terms in every project**, also without a voice. Where a word is to be avoided, the browser refuses an edit that brings it in. ([#5398](https://github.com/neokapi/neokapi/pull/5398))
- **A published bundle leaves out a translation that fails a check**, and the site shows the original text there. Correct the translation, and the next bundle has it. ([#5359](https://github.com/neokapi/neokapi/pull/5359))
- **A language whose voice was deleted isn't published** until you choose a voice that works. ([#5147](https://github.com/neokapi/neokapi/pull/5147), [#5359](https://github.com/neokapi/neokapi/pull/5359))
- **A voice score counts for the present words only.** After an edit, **Approve all that pass** leaves a text out until it has been judged again. ([#5147](https://github.com/neokapi/neokapi/pull/5147), [#5160](https://github.com/neokapi/neokapi/pull/5160))
- **A draft waits when its rules can't be read.** Before, it was written without them. ([#5281](https://github.com/neokapi/neokapi/pull/5281))
- **An emptied translation counts as not translated**, and the next run drafts it. ([#5249](https://github.com/neokapi/neokapi/pull/5249))

### Who may decide

- **A word to prefer or to avoid waits for another member**, also when its author manages terms. So does taking away such a rule. ([#4750](https://github.com/neokapi/neokapi/pull/4750), [#4642](https://github.com/neokapi/neokapi/pull/4642), [#4666](https://github.com/neokapi/neokapi/pull/4666), [#5258](https://github.com/neokapi/neokapi/pull/5258))
- **Where a rule applies is part of the review.** Limiting a rule to one brand or channel, or lifting such a limit, waits for another member. The page of the change says where it applies now and before. ([#5412](https://github.com/neokapi/neokapi/pull/5412)) The same review covers every form of a forbidden word, a rival's name or a name that stays untranslated: adding, changing or removing one waits. Writing such a word, or a preferred term, in another case waits, too. ([#5424](https://github.com/neokapi/neokapi/pull/5424))
- **Keeping a rule** takes the right to review, and to change the term in every project that has it. Without both, your answer is a suggestion. ([#5349](https://github.com/neokapi/neokapi/pull/5349))
- **Rejecting a translation** takes the permission to review its language. A member who may only translate edits the text or leaves a note. ([#5156](https://github.com/neokapi/neokapi/pull/5156), [#5204](https://github.com/neokapi/neokapi/pull/5204))
- **Changing a voice** takes the permission `manage_voice` in the whole workspace. Anybody else's change is a suggestion. ([#5281](https://github.com/neokapi/neokapi/pull/5281))
- **Terms of one region:** a member changes the terms of the brand or product they manage at once. A change that reaches further waits as a suggestion. ([#5254](https://github.com/neokapi/neokapi/pull/5254), [#5260](https://github.com/neokapi/neokapi/pull/5260))
- **Only an owner** makes or changes an owner, and only an owner buys credits or opens the billing portal. ([#4766](https://github.com/neokapi/neokapi/pull/4766), [#5089](https://github.com/neokapi/neokapi/pull/5089))
- **A role or a token can't grant more than its author holds**, and an API token works in the one workspace it was created in. ([#4758](https://github.com/neokapi/neokapi/pull/4758), [#4760](https://github.com/neokapi/neokapi/pull/4760), [#4797](https://github.com/neokapi/neokapi/pull/4797), [#5152](https://github.com/neokapi/neokapi/pull/5152), [#5159](https://github.com/neokapi/neokapi/pull/5159), [#5171](https://github.com/neokapi/neokapi/pull/5171))

### Files, repositories and streams

- **Translations go into the files your repository holds.** A pull request changes the texts of each file and leaves the rest as it is. A text without a translation of its own stays in the source language, and the pull request lists each file it leaves out, with the reason. ([#5178](https://github.com/neokapi/neokapi/pull/5178), [#5194](https://github.com/neokapi/neokapi/pull/5194), [#5198](https://github.com/neokapi/neokapi/pull/5198), [#5244](https://github.com/neokapi/neokapi/pull/5244))
- **A push sends the pictures, video and sound inside Word and PowerPoint files**, as before. The first push from a checkout says so now, and names the kinds. `exclude`, `max_size` and `enabled: false` under `assets:` in `kapi.yaml` keep them out. What earlier pushes sent stays on the server. ([#5409](https://github.com/neokapi/neokapi/pull/5409))
- **An upload is drafted at once**, and so is what a connector fetches. To choose the moment yourself, set **When new content arrives** to **Wait until somebody starts a run**, under **Settings → General** of the project. ([#5186](https://github.com/neokapi/neokapi/pull/5186))
- **Git connectors use https.** Change an `ssh`, `git://` or `git@host:path` address. An address on a private network is refused. ([#4837](https://github.com/neokapi/neokapi/pull/4837))
- **A repository feeds one project of a workspace** through the GitHub App. ([#5068](https://github.com/neokapi/neokapi/pull/5068))
- **A stream merges once**, and a stream created before this update can't be merged. Create a new one. A preview can't be merged: push the change itself to `main`. ([#5371](https://github.com/neokapi/neokapi/pull/5371))
- **A preview or a stream can fail where it passed**, on a limit or a rule that `main` has already. ([#5380](https://github.com/neokapi/neokapi/pull/5380))

### Automations

- The trigger `source.review.completed` and the automation `auto_translate_new_locale` are gone. Accepting a source text starts its drafts, and an added language is drafted, without either. ([#5399](https://github.com/neokapi/neokapi/pull/5399), [#4543](https://github.com/neokapi/neokapi/pull/4543))
- `reviewer` in the action `create_source_review` is ignored: everybody who may edit the source text is told. ([#5399](https://github.com/neokapi/neokapi/pull/5399))

<details>
<summary><strong>API clients</strong>: routes, answers and fields that changed</summary>

- `PUT /api/v1/<workspace>/<project>` records a change of target languages as a change to the project settings, which the next pull writes to `kapi.yaml`. It answers 409 for properties that `kapi.yaml` sets, and 403 `tool_token_refused` for an agent session's token. ([#4929](https://github.com/neokapi/neokapi/pull/4929))
- Restoring a project to a point in time is now `POST /api/v1/<workspace>/<project>/restore-to-point`. `restore` unarchives a project. ([#4800](https://github.com/neokapi/neokapi/pull/4800))
- `POST /api/v1/<workspace>/<project>/actions/<stream>/export` is removed. It answered every request with an error. `GET /api/v1/<workspace>/<project>/items/<stream>/translated?item=&locale=` answers how much of an uploaded document is translated, and `POST` to the same address takes the original file and answers with the translated one. ([#5327](https://github.com/neokapi/neokapi/pull/5327))
- `GET /api/v1/<workspace>/<project>/blocks/<stream>/<block>/fix-candidates` answers at most three translations approved for the same words, and one approved before the original changed, which carries `source`. ([#5345](https://github.com/neokapi/neokapi/pull/5345))
- Merging a pushed removal of a term reports `concept.updated` in place of `concept.deleted` while another project uses the term. ([#5348](https://github.com/neokapi/neokapi/pull/5348))
- Letting a term apply in the whole workspace answers 202 when the change waits for approval. It answered 200. ([#5330](https://github.com/neokapi/neokapi/pull/5330))
- gRPC `CreateProject` needs `workspace_id` and no longer takes `properties`. gRPC calls apply the permissions of the REST routes. ([#4698](https://github.com/neokapi/neokapi/pull/4698))
- The MCP voice tools, prompts and resources need the workspace. A term or voice change in a workspace with no project answers 409. ([#4104](https://github.com/neokapi/neokapi/pull/4104), [#4209](https://github.com/neokapi/neokapi/pull/4209))
- The MCP server's tools need the permission to view content, and refuse a client signed in without it. A token limited to one project works on that project, and the tools that act on the whole workspace refuse it. ([#5089](https://github.com/neokapi/neokapi/pull/5089))
- The MCP tools `tm_search` and `tm_import` use the workspace's content memory. ([#5089](https://github.com/neokapi/neokapi/pull/5089))
- Creating or removing a rule from corrections (`promote-rule`, `demote-rule`) needs permission to manage both terms and voice. ([#4126](https://github.com/neokapi/neokapi/pull/4126))
- `PUT /api/v1/<workspace>/<project>/members/<user>` answers 400 without a `role_id`. Deleting the binding of another group answers 404, and deleting a role in use 409 with the code `role_in_use`. ([#5152](https://github.com/neokapi/neokapi/pull/5152), [#5159](https://github.com/neokapi/neokapi/pull/5159))
- Roles, role overrides and deny rules answer 400 for a permission the server doesn't know, and name it. Before, they dropped it. The old name `manage_tm` is refused too: send `manage_memory`. A deny rule names at least one permission. `PUT /api/v1/<workspace>/role-overrides/owner` answers 400 without `manage_members`, and an empty list of permissions brings back the built-in ones of any role. ([#5171](https://github.com/neokapi/neokapi/pull/5171))
- `POST /api/v1/workspaces` answers 409 for an address that is in use or reserved, and 400 for one that has a wrong format or is one of Bowrain's own, such as `settings`. `PATCH /api/v1/<workspace>` answers the same for a new `slug`. `GET /api/v1/auth/check-slug` has the new reason `not_allowed` for Bowrain's own addresses. ([#5183](https://github.com/neokapi/neokapi/pull/5183), [#5195](https://github.com/neokapi/neokapi/pull/5195), [#5200](https://github.com/neokapi/neokapi/pull/5200))
- `GET /api/v1/<workspace>/digest-settings` answers `"frequency": "off"` for a person who has not chosen. It answered `daily`. ([#5189](https://github.com/neokapi/neokapi/pull/5189))
- Translating a text in the editor answers 503 with the code `context_unread` while its voice, terms or settings can't be read. ([#5281](https://github.com/neokapi/neokapi/pull/5281))
- `POST /api/v1/<workspace>/context-scans/<id>/approve` answers `profile: null` and `profile_action: "suggested"` for a voice that waits, and counts terms that wait in `concepts_suggested`. `GET /api/v1/<workspace>/permissions` answers with your own permissions in the workspace. ([#5281](https://github.com/neokapi/neokapi/pull/5281))
- A job names in `left_out` what its drafts were written without, such as a voice that no longer exists. ([#5281](https://github.com/neokapi/neokapi/pull/5281))
- A push is refused when a voice or a rule in it has no content or can't be read. It answers 403 when an operation of the project's context names a field twice, isn't an object, or says who recorded it. ([#5281](https://github.com/neokapi/neokapi/pull/5281), [#5318](https://github.com/neokapi/neokapi/pull/5318))
- An upload and a connector's fetch start a run, unless the project waits for a person (`converge: manual`). They use AI like any other run. `trigger` on a run has the new values `upload` and `fetch`. ([#5186](https://github.com/neokapi/neokapi/pull/5186))
- `POST /api/v1/<workspace>/<project>/context/deck/decide` needs the card's `base_revision` to keep a suggested term or a translation the server proposes for one. It answers 428 without it, and 409 `stale` with the present card when the term has changed. ([#5201](https://github.com/neokapi/neokapi/pull/5201), [#5205](https://github.com/neokapi/neokapi/pull/5205))
- `PATCH /api/v1/<workspace>/concepts/<id>` and `PATCH /api/v1/<workspace>/voice-profiles/<id>` save the fields you name, each with what it held and what it should hold. They take the place of `PUT`, which answers 405. Two changes of the same field answer 409 with the code `both_changed` and the record as it stands. `POST /api/v1/<workspace>/voice-profiles/upsert` is removed. ([#5226](https://github.com/neokapi/neokapi/pull/5226))
- Approving, rejecting, discarding or merging a change to the terms has new answers: 403 `approves_other_member` or `split_change`, 409 `change_edited` when the change was edited meanwhile, and 409 `approval_lapsed` when the approver may no longer approve it. The change then waits for approval again. ([#5260](https://github.com/neokapi/neokapi/pull/5260))
- `DELETE /api/v1/<workspace>/concepts/<id>/relations/<relation>` answers 409 for a `REPLACED_BY` relation. Send the removal as a change set. ([#5258](https://github.com/neokapi/neokapi/pull/5258))
- The author of a change set with `term.update`, `term.remove` or `relation.remove` can't merge it alone. ([#5253](https://github.com/neokapi/neokapi/pull/5253))
- The card of a suggested term can say `elsewhere` in `keep_refused`: the term also applies in a project whose terms the reader doesn't manage. A concept on a card has the new fields `projects` and `more_projects`. ([#5235](https://github.com/neokapi/neokapi/pull/5235))
- Only a person keeps or rejects what the server proposes: a translation of a term, or a term from a scan. A tool's token gets 403. ([#5205](https://github.com/neokapi/neokapi/pull/5205))
- `GET /api/v1/<workspace>/notification-preferences` answers `category`, `channels` with `web`, `email`, `push` and `desktop`, and `sends_email`. The fields `channel_web`, `channel_email`, `channel_push`, `channel_desktop`, `user_id` and `workspace_id` are gone. `PUT` answers with the preferences, and with 400 for a category that doesn't exist. ([#5184](https://github.com/neokapi/neokapi/pull/5184))
- `POST /api/v1/<workspace>/<project>/blocks/<stream>/bulk-apply-memory` is removed. It dropped links and formatting. Use `POST /api/v1/<workspace>/<project>/actions/<stream>/tm-translate` with a file as `item` and a language as `target_locale`. It works on the whole file. ([#5180](https://github.com/neokapi/neokapi/pull/5180))
- An MCP tool or a gRPC call that fails answers with a sentence and a reference to the log, and no longer with the text of the database. A call with an API token that the server can't look up at the moment answers 500 over MCP, 503 over REST and `UNAVAILABLE` over gRPC. It answered 401, so treat only a 401 as a token that no longer works. ([#5188](https://github.com/neokapi/neokapi/pull/5188))
- Merging a stream answers 409 with the reason when it has no parent, when its parent has moved on, when it was merged already or was created before this update, and for a preview. ([#5188](https://github.com/neokapi/neokapi/pull/5188), [#5371](https://github.com/neokapi/neokapi/pull/5371))
- `GET /api/v1/projects/<project>/ship.json` answers 404 for a stream the project doesn't have. It can answer 503 with `Retry-After` while the server judges a project for the first time. ([#5147](https://github.com/neokapi/neokapi/pull/5147))
- `POST /api/v1/<workspace>/<project>/context/redraft` answers 409 where no draft would be made, 403 for a restricted or published text the caller may not change, and 503 where that can't be read. ([#5156](https://github.com/neokapi/neokapi/pull/5156))
- `GET /api/v1/<workspace>/<project>/voice/<stream>/scores` and `/scores/<language>` are removed. `GET …/voice/<stream>/summary` gives the scores by language and voice, and how many translations wait for one. ([#5160](https://github.com/neokapi/neokapi/pull/5160))
- The server keeps the `X-Request-ID` of a request when it has 1 to 64 letters, digits, `.`, `_` or `-`. It replaces any other with an id of its own, which the answer names. ([#5162](https://github.com/neokapi/neokapi/pull/5162))
- A provider configuration needs its API key again when its type or address changes, and answers 400 for an unknown type. ([#4955](https://github.com/neokapi/neokapi/pull/4955), [#4801](https://github.com/neokapi/neokapi/pull/4801))
- `POST /api/v1/<workspace>/connectors` adds a connector and never replaces one. It answers 409 for an id in use, and when the project has connected the same repository, site, file or account. Change a connector with `PUT /api/v1/<workspace>/connectors/<id>`. ([#5068](https://github.com/neokapi/neokapi/pull/5068))
- A connector needs its credentials again when its address moves to another scheme, host or port. ([#5062](https://github.com/neokapi/neokapi/pull/5062))
- `author` in the history of a text is empty where it held an email address. `authorName` is unchanged. ([#5074](https://github.com/neokapi/neokapi/pull/5074))
- `POST /api/v1/<workspace>/<project>/reader/<stream>/fix` and `/fix-file` are removed. Use `POST /api/v1/<workspace>/projects/<project>/streams/<stream>/changes/propose`, which takes the same change set as `/changes` and needs permission to review. A finding of `GET …/reader/<stream>` now holds the change to send as `fix`. ([#5081](https://github.com/neokapi/neokapi/pull/5081))
- The voice among the rules of `GET …/reader/<stream>` has its parts in a field `voice`, and no field `from`. ([#5193](https://github.com/neokapi/neokapi/pull/5193))
- An address that names a project answers 503 while the server can't look the project up. It answered 404. ([#5120](https://github.com/neokapi/neokapi/pull/5120))
- Reading a project, its collections or its files in the Reader, changing its settings, uploading and deleting answer 503 with the code `source_owner_lookup_failed` while the server can't read where the project's source is edited. The `owner` of a passage has the new kind `unread` for the same case. ([#5139](https://github.com/neokapi/neokapi/pull/5139))
- A read or a write that fails on the server answers 500, or 503 while the store is unavailable, with a reference to the log. 1.4.0 often answered 404, 400 or 409, with the text of the database. You can try a 5xx again, and a 4xx is final. ([#5165](https://github.com/neokapi/neokapi/pull/5165))
- `GET` and `DELETE /api/v1/<workspace>/<project>/tags/<tag>` find a tag on `main`, or on the stream that `?stream=` names. They always answered 404. ([#5165](https://github.com/neokapi/neokapi/pull/5165))
- Adding a member to a project that doesn't exist answers 404, and so does naming a collection, an asset or a workspace membership that doesn't exist. Testing an AI provider that doesn't answer gives 502. ([#5165](https://github.com/neokapi/neokapi/pull/5165))
- A push whose stream can't be read answers 503 with the code `stream_lookup_failed`, and nothing of it is stored. Send the push again. Reading the sync tree, or the content memory entries and terms of one stream, answers the same, and so does making a tag. ([#5128](https://github.com/neokapi/neokapi/pull/5128), [#5139](https://github.com/neokapi/neokapi/pull/5139), [#5143](https://github.com/neokapi/neokapi/pull/5143))
- `POST /api/v1/projects/claim` can answer 503 with the code `project_claim_failed` and 409 with `project_claimed_by_another`. After a 503, make the same claim again. ([#5143](https://github.com/neokapi/neokapi/pull/5143))
- The lists of a project's streams always include `main`, also in `kapi stream list` and the MCP tool `list_streams`. `PATCH` on a stream answers 400 for the property `content_model_epoch`, which only the server sets. ([#5135](https://github.com/neokapi/neokapi/pull/5135))
- A review card and its copies have `place`, with `title`, `cell` and `key`, instead of `key`. ([#5360](https://github.com/neokapi/neokapi/pull/5360))
- Asset uploads need the content's SHA-256. A request without it gets 426. ([#4753](https://github.com/neokapi/neokapi/pull/4753))
- A source proposal can have the status `settled`: somebody wrote the wording it asked for. Deciding on it answers 409, as it does for one that is already approved or rejected. ([#5090](https://github.com/neokapi/neokapi/pull/5090))
- The voice correction response has `proposed` in place of `auto_promoted`. ([#4768](https://github.com/neokapi/neokapi/pull/4768))
- `GET /api/v1/<workspace>/<project>/preview/<item>` with a `locale` returns that language, and 404 for a language the project doesn't write. ([#5025](https://github.com/neokapi/neokapi/pull/5025))
- The list of a project's members needs the permission to view its content. ([#5037](https://github.com/neokapi/neokapi/pull/5037))
- Every read needs a permission. Reading a project, or what the projects share, such as the connectors, voice profiles and activity, needs the permission to view content. Without it, an address that names the project answers 403. A job, connector or memory entry of that project answers 404, as one that doesn't exist does. ([#4792](https://github.com/neokapi/neokapi/pull/4792), [#5058](https://github.com/neokapi/neokapi/pull/5058))
- A project's extraction settings and its AI usage need the permission to manage the project. Invoices are for the workspace's owner. ([#5058](https://github.com/neokapi/neokapi/pull/5058))
- Approving a change that came from a push needs `shown`, the digests of what the page showed, and answers 428 without it. When a term of the change was edited after the approval, a merge answers 409 and the change waits for approval again. ([#5349](https://github.com/neokapi/neokapi/pull/5349))
- `GET /api/v1/<workspace>/activities` and `/activities/seen`, `/loop-rollup`, `/tasks` with its routes, and `/changesets/counts` are gone. Use `/feed`, `/drafting`, `/review/queue` and the status filter of `/changesets`. Nothing replaces `/activities/seen`. ([#5399](https://github.com/neokapi/neokapi/pull/5399))
- `source.review.completed` isn't published any more. ([#5374](https://github.com/neokapi/neokapi/pull/5374), [#5399](https://github.com/neokapi/neokapi/pull/5399))
- `GET /api/v1/<workspace>/<project>/context/deck` has a new optional field `where.in`. ([#5390](https://github.com/neokapi/neokapi/pull/5390))
- `GET /api/v1/<workspace>/audit-log` gives an entry about one text or one document its place in `at`. ([#5400](https://github.com/neokapi/neokapi/pull/5400))
- Sending a change set can answer `merged`, and turning down a term in use `dropped`, where a workspace has nobody else who may approve. The answer to a context push has a new list `in_effect`. ([#5404](https://github.com/neokapi/neokapi/pull/5404))
- `GET /api/v1/<workspace>/<project>/streams/<name>/diff` answers with `change_type`, `place`, `locale`, `source`, `text` and `was` for each change, 200 at a time from `?offset=`, and without `block_id`. The MCP tool `diff_streams` answers with the same list as text. ([#5405](https://github.com/neokapi/neokapi/pull/5405))

</details>

## How to upgrade

**On bowrain.cloud** the server is up to date already. Reload the web app. On each machine and in CI, update kapi and the plugin, for example with `brew upgrade kapi-cli bowrain-cli`. Then rename the settings that the kapi 1.5.0 notes list. kapi for Windows follows in a few days. On Windows, update kapi first and the plugin after it, because an older kapi doesn't open a project that the new plugin has opened.

**On a server of your own:**

1. Back up the PostgreSQL database.
2. Set `BOWRAIN_APP_PUBLIC_URL`, the address people open in a browser. Without it, the server sends no email that holds a link. The reference `compose.yaml` stops with a message while it is empty, and takes the `BOWRAIN_SMTP_*` settings of your mail server. ([#5179](https://github.com/neokapi/neokapi/pull/5179), [#5184](https://github.com/neokapi/neokapi/pull/5184), [#5189](https://github.com/neokapi/neokapi/pull/5189))
3. For the GitHub App, set `GITHUB_APP_CLIENT_ID` and `GITHUB_APP_CLIENT_SECRET`. ([#4327](https://github.com/neokapi/neokapi/pull/4327))
4. Copy the text of each voice that exists only on the server, and write it again after the update. The list of voices starts empty then. A person who may manage voices pushes each project, and the push brings its voices back. The server keeps the old ones in the table `voice_profiles_legacy`.
5. Update the server and the worker together. The server updates its database when it starts, and stops when it can't. ([#4563](https://github.com/neokapi/neokapi/pull/4563), [#5372](https://github.com/neokapi/neokapi/pull/5372))
6. Bowrain then checks the source texts and the translations of each project once. ([#5249](https://github.com/neokapi/neokapi/pull/5249), [#5372](https://github.com/neokapi/neokapi/pull/5372))
7. Ask everybody to update kapi and its plugin. A project refuses a push from an older kapi once kapi 1.5.0 has pushed to it, or somebody uploaded a file. ([#5397](https://github.com/neokapi/neokapi/pull/5397))
8. If you use `BOWRAIN_AUDIT_RETENTION_DAYS`, push every project once before you set or shorten it. The first push reads the log to find corrections made on the server.

The server's own `BOWRAIN_*` settings keep their names. The variables that kapi reads have new ones, such as `KAPI_SERVER_TOKEN`. The [kapi 1.5.0 notes](https://github.com/neokapi/neokapi/releases/tag/v1.5.0) have the table, under **Settings and variables have new names**.

## Other changes

<details>
<summary>Permissions</summary>

- Each route, MCP tool and event stream checks what the caller may do in the project it acts on. A record of another project answers 404, as a record that doesn't exist does. ([#4760](https://github.com/neokapi/neokapi/pull/4760), [#4759](https://github.com/neokapi/neokapi/pull/4759), [#4732](https://github.com/neokapi/neokapi/pull/4732), [#4785](https://github.com/neokapi/neokapi/pull/4785), [#4735](https://github.com/neokapi/neokapi/pull/4735), [#4703](https://github.com/neokapi/neokapi/pull/4703))
- A flow and every tool job keep approved translations. Drafting an approved translation again needs permission to review its language. ([#4775](https://github.com/neokapi/neokapi/pull/4775))
- Under a policy that blocks approving your own work, you can't approve your wording after a push copies it to another file. ([#4772](https://github.com/neokapi/neokapi/pull/4772))
- The lists of projects, activity, jobs and connectors, and their counts, hold the projects whose content you may view. So do the live updates of an open page, which follow a change to your access within 30 seconds. ([#5074](https://github.com/neokapi/neokapi/pull/5074))
- Over the MCP server and gRPC, a project whose content you may not view isn't found by id, by name or in a list. You see the change sets that concern only what you may view. ([#5089](https://github.com/neokapi/neokapi/pull/5089))
- An API token limited to one project, with the scope `project:<id>:*`, reads that project's lists, counts and live updates, and nothing else of the workspace. ([#5058](https://github.com/neokapi/neokapi/pull/5058), [#5074](https://github.com/neokapi/neokapi/pull/5074))
- API tokens can call the MCP server. ([#4193](https://github.com/neokapi/neokapi/pull/4193))

</details>

<details>
<summary>Suggestions</summary>

- A suggested change to a voice is a question about that voice, with each field before and after. Accepting it changes the voice for every project of the workspace, and needs the permission to manage voices in the workspace. If the voice changes while you read, the page shows the question again. ([#5082](https://github.com/neokapi/neokapi/pull/5082))
- A wording you suggested for a text closes by itself when somebody writes exactly that wording. You are told who wrote it, or that a reviewer approved or rejected it, with the reason. ([#5090](https://github.com/neokapi/neokapi/pull/5090))
- A wording you suggest for a source text keeps the formatting and the variables of the text. ([#5104](https://github.com/neokapi/neokapi/pull/5104))
- A key that you hold down on a suggestion decides that one, and no longer the next ones too. ([#5133](https://github.com/neokapi/neokapi/pull/5133))
- The card of a suggested term says whether to write or avoid the word, and in which language. ([#5326](https://github.com/neokapi/neokapi/pull/5326))
- The card of a suggested term names the member who wrote it, whether the term came from the app, the API or a push. ([#5182](https://github.com/neokapi/neokapi/pull/5182))
- The card of a translation that Bowrain proposes for a term shows its other forms too, such as the plural. Change or remove them before you keep it. When you keep a wording of your own, add its forms yourself. If you don't manage the terms of every project the term is used in, the button says **Suggest**, and your wording goes to somebody who does. ([#5205](https://github.com/neokapi/neokapi/pull/5205))
- What the same assistant suggests in several sessions is one question, and one answer settles it. Bowrain no longer asks about terms that arrived with a pull. ([#5082](https://github.com/neokapi/neokapi/pull/5082))

</details>

<details>
<summary>Reading a text</summary>

- **Approved before**, beside a text, shows what was approved for the same words and the text's own earlier version. It no longer shows a similar text, on the web, on the phone and in the MCP tool `review_block`. Search the content memory to find one. ([#5157](https://github.com/neokapi/neokapi/pull/5157))
- An item in Review opens faster in a large project. With 150,000 texts, the server read the rules and the history of one text in over 8 seconds, and now in 16 milliseconds. ([#5157](https://github.com/neokapi/neokapi/pull/5157))
- A text of a large workbook opens faster. In one with 50,000 cells it took 0.8 seconds, and now takes 0.2. ([#5256](https://github.com/neokapi/neokapi/pull/5256))
- The earlier version shown for a text comes from its own project and its own language. A text whose only earlier version was from another project shows none. ([#5149](https://github.com/neokapi/neokapi/pull/5149), [#5154](https://github.com/neokapi/neokapi/pull/5154))
- A rejection takes back the approval of that text in that project. When another project has approved the same pair, its approval stays. ([#5161](https://github.com/neokapi/neokapi/pull/5161))
- A recycled translation has the links, images and other codes of the text it goes into, and waits for review when they differ. The content memory keeps one entry for each link of a sentence that occurs with several. ([#5181](https://github.com/neokapi/neokapi/pull/5181), [#5192](https://github.com/neokapi/neokapi/pull/5192))
- **Fix** and an edit by an agent change only the words that differ, so the other words keep their bold, links and marks. ([#5163](https://github.com/neokapi/neokapi/pull/5163))
- The Voice page opens when a voice states no personality. In 1.4.0 one such voice closed the page for the whole workspace. ([#5164](https://github.com/neokapi/neokapi/pull/5164))
- A table shows its empty cells, so every text stands under its own heading. ([#5217](https://github.com/neokapi/neokapi/pull/5217))
- The strings of a JSON, YAML, properties or gettext file are shown under their keys. ([#5099](https://github.com/neokapi/neokapi/pull/5099))
- Review leaves out test languages, such as `qps`, unless you follow one. ([#5106](https://github.com/neokapi/neokapi/pull/5106))
- A character reference in a file, such as `&mdash;`, is shown as its character in Review, in the editor and on the phone. 1.4.0 showed "styled text" in its place. ([#5111](https://github.com/neokapi/neokapi/pull/5111))
- In a Word document, a figure number, a page number or a reference such as "see Figure 1" reads as Word shows it. Before, "styled text" stood in its place. A footnote, an equation and a symbol are named, and a line break at the end of a text shows nothing. ([#5423](https://github.com/neokapi/neokapi/pull/5423))

</details>

<details>
<summary>Pushes and runs</summary>

- Claiming a project puts it in a workspace you own, and you can review in it at once. A claim that fails part way can be made again. ([#5143](https://github.com/neokapi/neokapi/pull/5143))
- A sign-in that fails says what happened: you cancelled it, it expired, your email address isn't verified, or two clocks disagree. ([#5165](https://github.com/neokapi/neokapi/pull/5165))
- An email shows names, titles and texts the way they were typed. ([#5176](https://github.com/neokapi/neokapi/pull/5176), [#5179](https://github.com/neokapi/neokapi/pull/5179))
- A push that is refused says why with a stable code. One that is slowed down says when to try again. ([#4807](https://github.com/neokapi/neokapi/pull/4807), [#4806](https://github.com/neokapi/neokapi/pull/4806))
- A push keeps the notes and marks people put on a sentence, also when the sentence changes. So does a connector that reads its pages again. ([#5016](https://github.com/neokapi/neokapi/pull/5016))
- The approval of an original text stays when a push, an upload or a fetch sends the same text again. In 1.4.0 it was lost, for example after an edit to another text of the file. ([#5358](https://github.com/neokapi/neokapi/pull/5358))
- A status written in a bilingual file is not taken as an approval. ([#4774](https://github.com/neokapi/neokapi/pull/4774))
- An approval counts for the wording, file and variant it was made on. One that doesn't say which wording it is about counts for none. A rejection that doesn't say so holds its text back until somebody writes another translation or decides again. ([#4685](https://github.com/neokapi/neokapi/pull/4685), [#4686](https://github.com/neokapi/neokapi/pull/4686), [#5219](https://github.com/neokapi/neokapi/pull/5219))
- A push over a file with more than 65,535 texts is stored, and a push that takes longer than 15 minutes is no longer reported as failed while it goes on. ([#5257](https://github.com/neokapi/neokapi/pull/5257))
- A canceled run stops, and the next one takes up what it left. ([#4862](https://github.com/neokapi/neokapi/pull/4862))
- A run reports what it drafted with AI, what it recycled and what was there already. ([#4813](https://github.com/neokapi/neokapi/pull/4813))
- Files translated into several languages at once keep the voice score and the translation candidates of every language. Before, two languages drafted at the same time could lose both, and an approved translation could be drafted again without need. ([#5121](https://github.com/neokapi/neokapi/pull/5121))
- A pause that an AI provider asks for holds back that provider's key only. ([#4811](https://github.com/neokapi/neokapi/pull/4811))
- When two members send the same rule, one approval is enough. The other change closes by itself once everything in it is in force. ([#5406](https://github.com/neokapi/neokapi/pull/5406))

</details>

<details>
<summary>Connectors</summary>

- Two projects can connect repositories of the same name. In 1.4.0 the second connector replaced the first. ([#5068](https://github.com/neokapi/neokapi/pull/5068))
- Each workspace has its own checkout of a repository, and a connector's token goes only to the host of its address. ([#5049](https://github.com/neokapi/neokapi/pull/5049))

</details>

<details>
<summary>Bowrain Desktop and the phone</summary>

- Choose the server when you sign in, or set it for your organization with the managed preference `ServerURL` of `io.github.neokapi.bowrain`. `KAPI_SERVER_URL` replaces `BOWRAIN_SERVER_URL`. ([#4365](https://github.com/neokapi/neokapi/pull/4365), [#4367](https://github.com/neokapi/neokapi/pull/4367), [#4369](https://github.com/neokapi/neokapi/pull/4369))
- **Settings** in Bowrain Desktop shows the license texts of the app and of the software in it. ([#5230](https://github.com/neokapi/neokapi/pull/5230))

</details>

<details>
<summary>Hosting</summary>

- New settings for the worker: `BOWRAIN_TRANSLATION_CONCURRENCY` (16 by default) and `BOWRAIN_WORKSPACE_SHARE` (0.5). ([#4521](https://github.com/neokapi/neokapi/pull/4521), [#4536](https://github.com/neokapi/neokapi/pull/4536))
- The server keeps the terms of its projects in memory up to 64 MB in all and 32 MB for one project. The terms of a larger project are read from the database for every check, and the log says so once. ([#5168](https://github.com/neokapi/neokapi/pull/5168))
- The server's log leaves out the values in an address, such as search words and one-time codes. `request.query` holds the names only. ([#5046](https://github.com/neokapi/neokapi/pull/5046))
- A canceled request stops its query in PostgreSQL. ([#4552](https://github.com/neokapi/neokapi/pull/4552))
- A panic in background work is logged and ends only that round. A run that panics three times in a row stops and says so. ([#4696](https://github.com/neokapi/neokapi/pull/4696), [#4793](https://github.com/neokapi/neokapi/pull/4793), [#4941](https://github.com/neokapi/neokapi/pull/4941))
- A translation job reads only the decisions of its own file, in its own language, so a worker needs less memory for a large project. ([#5375](https://github.com/neokapi/neokapi/pull/5375))

</details>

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

Server images are published as `ghcr.io/neokapi/bowrain-server:1.5.0`, `ghcr.io/neokapi/bowrain-worker:1.5.0`, `ghcr.io/neokapi/bowrain-web:1.5.0` and `ghcr.io/neokapi/bowrain-keycloak:1.5.0`. To pull them, sign in with `docker login ghcr.io`, with an account that can read the neokapi packages.

Plugin archives, each with a signature bundle (`.sigstore.json`), and Bowrain Desktop for macOS and Linux are attached below. `checksums.txt` lists the plugin archives. GitHub shows the SHA-256 checksum of every file below. The Windows installers and packages follow a few days after this release.
