# Bowrain 1.5.0

_Changes since [`bowrain-v1.4.0`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.4.0)._

Bowrain 1.5.0 shows your team its content and the decisions behind it, on the web and on the phone. You can see why a rule applies and what a change would affect before you make it. A pull request gets a report of the content it changes and a preview of its translations. Work that has to wait says what it waits for, and resumes on its own when it can.

## What your team can do now

### Find your work in four places

The web app has four places, **Home**, **Review**, **Content** and **Context**, with **Settings** beside them. One picker says which project you are looking at, and your choice stays as you move between them. ([#5021](https://github.com/neokapi/neokapi/pull/5021))

**Home** says what needs you and what changed. **Needs you** has a row for each kind of entry in Review, with its number. It also names the work whose AI drafting is paused, with the reason and the button that helps. **What changed** shows the text or the rule itself, and an entry about a text opens it in its document. **Projects**, or **Languages** when you picked a project, shows how much is translated and approved. ([#5330](https://github.com/neokapi/neokapi/pull/5330))

A decision about a term or a voice also says there what it led to, such as "42 texts checked, 9 drafted again, 3 wait for you". A click on a number lists its texts. ([#5347](https://github.com/neokapi/neokapi/pull/5347))

A push shows up to three of its texts, with each change marked, and a link to the rest. What one person pushed to a project on one day is one card. ([#5364](https://github.com/neokapi/neokapi/pull/5364))

**Settings** has five tabs, **General**, **People**, **Connections**, **Automations** and **Billing**, for the workspace or for the project you picked. Under **People**, an owner or admin gives a member another role or removes them. ([#5037](https://github.com/neokapi/neokapi/pull/5037))

**Content** lists the documents of a project, with a column for each language that shows how much of a document is translated and how many of its texts wait for approval. Pick a collection, a language, or only the documents with texts that are not translated, fail a check, wait for approval or were rejected. A click on a cell opens the document in that language. With **All projects** picked, you see a table of your projects first. ([#5187](https://github.com/neokapi/neokapi/pull/5187), [#5347](https://github.com/neokapi/neokapi/pull/5347))

A file you upload, and what **Fetch now** brings in from a website or a design, is drafted at once. You click nothing more, and the drafts use AI credits. To choose the moment yourself, open **Settings → General** of the project and set **When new content arrives** to **Wait until somebody starts a run**. ([#5186](https://github.com/neokapi/neokapi/pull/5186))

The activity list says what happened in sentences, in the language of your interface, and names the project of each row: "2 German translations fail a check". 1.4.0 showed an English line from the server, such as "quality gate checks failed for de". ([#5122](https://github.com/neokapi/neokapi/pull/5122))

A bell shows what is new for you, such as a task, a review request or a mention, and each item opens the page it is about. A notification or an email about one text opens that text in its document, on the web and on the phone. ([#5015](https://github.com/neokapi/neokapi/pull/5015), [#5316](https://github.com/neokapi/neokapi/pull/5316))

### Decide everything on one page

**Review** lists all that waits for you, with a filter for each kind: changes to terms, suggestions, source text and translations. An item opens in its document with the buttons above it, and **Later** goes on to the next one. A suggestion opens at once, and the texts it changes are counted after it. ([#5091](https://github.com/neokapi/neokapi/pull/5091), [#5045](https://github.com/neokapi/neokapi/pull/5045), [#5126](https://github.com/neokapi/neokapi/pull/5126), [#5138](https://github.com/neokapi/neokapi/pull/5138))

A term that somebody suggests waits there too, with what it would add, change or remove. **Keep** does what the card shows. If the term has changed in between, you see the card again as it is now. ([#5201](https://github.com/neokapi/neokapi/pull/5201))

A term and a language are one entry, also when Bowrain proposes a translation for the same term, and when several projects use it. The card names those projects. The entry is for members who manage terms in each of them. ([#5235](https://github.com/neokapi/neokapi/pull/5235))

### Keep a source text corrected in Bowrain

When somebody corrects a source text in Bowrain, a push of the older text from the file no longer replaces it. When the file has changed too, **Conflicts** in Review shows both texts. A member who may edit the source keeps Bowrain's text, takes the file's or writes another. The rest of the push goes through. ([#5096](https://github.com/neokapi/neokapi/pull/5096), [#5110](https://github.com/neokapi/neokapi/pull/5110))

### See the content and why a rule applies

**Context → Explore** shows a map of your content by product, channel, collection or file, on the web and on the phone. ([#4069](https://github.com/neokapi/neokapi/pull/4069), [#4070](https://github.com/neokapi/neokapi/pull/4070), [#4085](https://github.com/neokapi/neokapi/pull/4085), [#4087](https://github.com/neokapi/neokapi/pull/4087), [#4164](https://github.com/neokapi/neokapi/pull/4164), [#4165](https://github.com/neokapi/neokapi/pull/4165), [#4174](https://github.com/neokapi/neokapi/pull/4174), [#4182](https://github.com/neokapi/neokapi/pull/4182))

- Open a text to see the voice and terms that apply to it, where each one was set, the texts like it and the decisions made about it.
- Try a change, such as a new term rule or another voice, and see what it would affect before anyone makes it.
- Draft a translation again from its decision. The new draft waits for review.
- Pin a collection to keep it at hand for the whole team. **Pinned** on the web and on the phone shows its state and starts a review of it. ([#4093](https://github.com/neokapi/neokapi/pull/4093), [#4099](https://github.com/neokapi/neokapi/pull/4099), [#4187](https://github.com/neokapi/neokapi/pull/4187), [#4191](https://github.com/neokapi/neokapi/pull/4191), [#4226](https://github.com/neokapi/neokapi/pull/4226))

### Read, edit and approve a text on its page

A document opens as a page with the whole text, in the original or in any of its languages. It replaces the Reader, whose links still work. ([#5067](https://github.com/neokapi/neokapi/pull/5067), [#5081](https://github.com/neokapi/neokapi/pull/5081), [#5114](https://github.com/neokapi/neokapi/pull/5114))

- The row under the document's name finds words in it, in the original or the translation, as the page shows them. It also shows only the texts that are not translated, wait for approval or are rejected, each with its number. ([#5166](https://github.com/neokapi/neokapi/pull/5166), [#5170](https://github.com/neokapi/neokapi/pull/5170))
- A Word document, a presentation, a web page or an e-book has its own alignment, colors and text sizes on the page, on the web and on the phone. ([#5233](https://github.com/neokapi/neokapi/pull/5233), [#5243](https://github.com/neokapi/neokapi/pull/5243), [#5248](https://github.com/neokapi/neokapi/pull/5248))
- An Excel workbook is shown as its sheets, with the text of each cell in the language you picked and with the cell's colors, alignment and text size. A text that several cells share is one text, and the page says in how many other cells it stands. Texts of a hidden sheet, row or column say **Hidden**. A workbook that Bowrain holds already looks as before until its file is pushed or uploaded again. ([#5263](https://github.com/neokapi/neokapi/pull/5263), [#5284](https://github.com/neokapi/neokapi/pull/5284))
- Edit a text where it stands, approve or reject its translation, and leave a note about it. The page shows the buttons your role allows.
- **Save and next** saves your text and opens the next one for writing, and so do Ctrl+Enter and Cmd+Enter. Under the field you see which codes of the original your text still lacks, such as bold or a link. A click puts one in. ([#5175](https://github.com/neokapi/neokapi/pull/5175))
- **Reject** asks what is wrong, and the next draft is written with your answer. **Draft again** asks for a new draft at once, for a rejected translation or one whose original has changed. The page follows the draft to its end: it shows the new text, or says why there is none. ([#5156](https://github.com/neokapi/neokapi/pull/5156), [#5162](https://github.com/neokapi/neokapi/pull/5162))
- Beside the text you see the recycled translation, the terms and the voice that apply, and how the translation was written. While you write a translation, a click on a term puts its translation in at the cursor. ([#5193](https://github.com/neokapi/neokapi/pull/5193), [#5209](https://github.com/neokapi/neokapi/pull/5209))
- **Earlier versions** lists each wording the translation had, with who wrote it, when, and the last decision on it. **Restore** writes one back, and it waits for approval again. **Other languages** shows the text in each language it is written in. ([#5193](https://github.com/neokapi/neokapi/pull/5193))
- Select words of the original to **Add a term**: give its translation, or choose **Do not translate** for a name or **Do not use**. ([#5209](https://github.com/neokapi/neokapi/pull/5209))
- Words with a finding are underlined, and beneath the text you see the new words. **Fix** writes them. **Suggest this change** sends them to somebody who may edit.
- An original that comes from a repository or a connector is edited there, and the page names the place. You edit and approve its translations here.
- Approving a translation whose original has changed counts for the original as it is now. Before, the translation stayed marked. If the original changes while you read, nothing is recorded, and you see the new one first, on the page and in Review. ([#5259](https://github.com/neokapi/neokapi/pull/5259))

**Download translation**, on the page of a document you uploaded, gives you the file in the language you picked. Choose the original file again, and Bowrain writes the translation into it. You see first how many texts are translated and how many still wait for approval. Bowrain keeps nothing of the file. Bowrain Desktop opens the page in the browser for this. ([#5327](https://github.com/neokapi/neokapi/pull/5327))

**Copy link** gives a teammate a link to one text, or to the words you selected in it. The **Open in Bowrain Desktop** banner opens the same place in the desktop app. ([#5067](https://github.com/neokapi/neokapi/pull/5067), [#5112](https://github.com/neokapi/neokapi/pull/5112))

### Decide on the phone

The phone app has the same places as the web app: **Home**, **Review**, **Content**, **Context** and **Settings**. ([#5169](https://github.com/neokapi/neokapi/pull/5169))

- **Review** has two parts. **Suggestions** holds the changes to words and rules: each card shows what changes, where it applies and its impact, and you keep, edit or drop it. **Translations** holds the translations. The number on the tab says how much waits for you. ([#4188](https://github.com/neokapi/neokapi/pull/4188), [#5169](https://github.com/neokapi/neokapi/pull/5169))
- **Fix** offers only translations that somebody approved: for the same words, or for this text before its original changed. ([#5345](https://github.com/neokapi/neokapi/pull/5345))
- When somebody changed the text while you corrected it, your words are kept. **See your correction** shows them beside the text as it is now. ([#5345](https://github.com/neokapi/neokapi/pull/5345))
- **Content** lists the documents and the languages of a project. Open a document to read the original or a translation. It shows tables as tables, opens at the text you came for, and marks terms, findings, notes and decisions on their words. ([#5360](https://github.com/neokapi/neokapi/pull/5360))
- **Activity** is a part of **Home**. **Explore** and **Pinned** are the parts of **Context**, and your account is under **Settings**.

### Choose which emails you get

Your user settings have a switch for each kind of email that Bowrain sends at once: changes to approve and tasks, quality gates, and work that stopped. Each of these emails links to its switch. The switches belong to one workspace. A change that you can approve still waits in **Review** when its email is off. ([#5184](https://github.com/neokapi/neokapi/pull/5184))

The email digest is off until you choose it. It goes out once a day or once a week, holds what you haven't read in one workspace, and names that workspace. Each entry links to what it is about, and it leaves out what you may no longer open. ([#5189](https://github.com/neokapi/neokapi/pull/5189), [#5316](https://github.com/neokapi/neokapi/pull/5316))

The email that welcomes a new person says what to do first: bring in content, answer a question in **Review**, and read it in its document. ([#5173](https://github.com/neokapi/neokapi/pull/5173))

### See what an agent wrote for a member

Work an agent did for you is shown as yours, with the agent as co-author. A filter in review shows only co-authored work or only your own, and **Approve all passing** approves only what the filter shows. ([#4277](https://github.com/neokapi/neokapi/pull/4277), [#4282](https://github.com/neokapi/neokapi/pull/4282), [#4285](https://github.com/neokapi/neokapi/pull/4285), [#4286](https://github.com/neokapi/neokapi/pull/4286), [#4287](https://github.com/neokapi/neokapi/pull/4287), [#4300](https://github.com/neokapi/neokapi/pull/4300))

The member who directed an agent can approve its work. In a team that separates writing from approving, that approval is recorded as a self-review, and a colleague's approval is still needed. ([#4268](https://github.com/neokapi/neokapi/pull/4268), [#4799](https://github.com/neokapi/neokapi/pull/4799))

### See a pull request's effect on content

With the GitHub App connected, a pull request gets a check that counts the content it changes in each collection, and how much of it each language already holds in content memory. You can also have the report posted as a comment. ([#4344](https://github.com/neokapi/neokapi/pull/4344))

The report lists the first 20 texts that the pull request adds or changes, with the languages in which content memory has no translation yet. A changed text links to its place in the document. In a private repository, it also names the words that a term rule says to avoid. A report on a pull request from a fork of a public repository leaves out what content memory holds. ([#5319](https://github.com/neokapi/neokapi/pull/5319))

- `kapi push --preview` in the pull request's CI job gives it a preview of its own. Translations the content memory already holds are filled in. AI drafting starts when a project manager adds the label `bowrain:draft`. ([#4494](https://github.com/neokapi/neokapi/pull/4494), [#4522](https://github.com/neokapi/neokapi/pull/4522), [#4524](https://github.com/neokapi/neokapi/pull/4524), [#4601](https://github.com/neokapi/neokapi/pull/4601))
- Reviews of recycled translations made in the preview carry over when the pull request merges into the tracked branch. The preview closes with the pull request, or after 14 days without activity. ([#4523](https://github.com/neokapi/neokapi/pull/4523), [#4527](https://github.com/neokapi/neokapi/pull/4527))
- An owner of the GitHub account or organization connects the App by signing in with GitHub. ([#4327](https://github.com/neokapi/neokapi/pull/4327))

### Know what a project waits for

The **Runs** page shows one state for each stream: working, held, needs a person, behind or up to date. ([#4497](https://github.com/neokapi/neokapi/pull/4497))

- Work is held when credits run out, a usage limit is reached or the AI service is down. It resumes when the cause is gone, and translations the content memory holds are filled in meanwhile. ([#4345](https://github.com/neokapi/neokapi/pull/4345), [#4431](https://github.com/neokapi/neokapi/pull/4431), [#4950](https://github.com/neokapi/neokapi/pull/4950), [#4963](https://github.com/neokapi/neokapi/pull/4963))
- **Recheck** runs the checks again and redrafts the model's translations that fail. **Try again** starts over the files that were left for a person. ([#4551](https://github.com/neokapi/neokapi/pull/4551), [#4534](https://github.com/neokapi/neokapi/pull/4534))
- A draft that fails a check is drafted once more with the finding in the prompt. If it fails again, it waits for review. ([#4909](https://github.com/neokapi/neokapi/pull/4909))
- When a release improves how translations are drafted, the page asks whether to translate older drafts again or keep them. ([#4546](https://github.com/neokapi/neokapi/pull/4546), [#4557](https://github.com/neokapi/neokapi/pull/4557))
- Large projects are drafted by several jobs at once, and workspaces share the capacity. ([#4521](https://github.com/neokapi/neokapi/pull/4521), [#4536](https://github.com/neokapi/neokapi/pull/4536))

### Publish translations to your builds

A project can publish its approved translations to a delivery address, and a build reads them with `kapi pull --bundle` without calling the server. `kapi stream tag` marks a release, and `kapi pull --at <tag>` reads the translations as they stood then. ([#4558](https://github.com/neokapi/neokapi/pull/4558), [#4597](https://github.com/neokapi/neokapi/pull/4597), [#4421](https://github.com/neokapi/neokapi/pull/4421))

A frozen language is still published and pulled, and no longer drafted. ([#4794](https://github.com/neokapi/neokapi/pull/4794))

### Change terms with review

A term edited under **Context → Terms**, or marked **Do not translate** or **Do not use** on a document's page, becomes a change. **Send for review** puts it under **Changes** in Review, where another member sees each text it affects before deciding. A term added with its translation applies at once when you may manage terms, and is a suggestion when you may not. ([#5007](https://github.com/neokapi/neokapi/pull/5007), [#5091](https://github.com/neokapi/neokapi/pull/5091), [#5209](https://github.com/neokapi/neokapi/pull/5209))

Two people can change the same term or voice at the same time. When they change different parts, both changes stay. When they change the same part, the second save writes nothing, names the part, and keeps what you typed. In 1.4.0 the later save put back what the first had changed, and said nothing. The same holds when one of the two works in a checkout: `kapi push` shows both versions, and the person at the checkout chooses. ([#5226](https://github.com/neokapi/neokapi/pull/5226), [#5253](https://github.com/neokapi/neokapi/pull/5253))

### Change your handle

**Change handle** in the user settings changes the address of your personal workspace. The workspace keeps its terms, content memory, usage and email choices, and the old address stays reserved for you for 30 days. The `server.url` in the `kapi.yaml` of a connected repository names the address, so change it there too. Connections to GitHub, GitLab and websites, and API tokens, need nothing. ([#5200](https://github.com/neokapi/neokapi/pull/5200))

## Known faults

- `kapi push` doesn't send translations that a repository already has in files of their own, such as `nb.json` beside `en.json`. Bowrain drafts those texts, and the next `kapi pull` or `kapi up` replaces the wording in the files. Don't connect such a repository yet.
- A rule you keep on the web or on the phone has no effect yet. Keep it in the checkout with `kapi rules keep <id>` and push it.

The [kapi 1.5.0 notes](https://github.com/neokapi/neokapi/releases/tag/v1.5.0#known-faults) say more about both.

## What breaks, and what to do

### A server of your own

The server stops at start when it can't open or update its database. ([#4563](https://github.com/neokapi/neokapi/pull/4563))

Emails need `BOWRAIN_APP_PUBLIC_URL`, the address people open in a browser. Every link in an email starts with it. Without it, the server doesn't send the emails that hold a link, such as invitations, the digest and the ones about a change to approve, and its log names the setting. The reference `compose.yaml` stops with a message while it is empty. That file also takes the `BOWRAIN_SMTP_*` settings of your mail server, and Bowrain sends no emails until they are set. ([#5179](https://github.com/neokapi/neokapi/pull/5179), [#5184](https://github.com/neokapi/neokapi/pull/5184), [#5189](https://github.com/neokapi/neokapi/pull/5189))

### kapi reads new names

The key `bowrain:` in `kapi.yaml` is now `server:`. The variables that kapi and the plugin read have new names, such as `KAPI_SERVER_TOKEN` for `BOWRAIN_AUTH_TOKEN`, and the old ones are ignored without a message. The server's own `BOWRAIN_*` settings keep their names. The [kapi 1.5.0 notes](https://github.com/neokapi/neokapi/releases/tag/v1.5.0) have the full table and the changes to pull, push, target languages and `automations:`. ([#4608](https://github.com/neokapi/neokapi/pull/4608))

### Translations go into the files your repository holds

For a repository connected to a project, a pull request with translations changes the texts in each file and leaves the rest of the file as it is. ([#5178](https://github.com/neokapi/neokapi/pull/5178))

- **Links and images are the file's own.** When somebody corrects a link on the branch, the translated file gets the corrected one. ([#5194](https://github.com/neokapi/neokapi/pull/5194))
- **A text without a translation of its own stays in the source language.** This is so for a sentence that changed until its new draft is there, also when somebody had approved the earlier translation, and for a translation that a reviewer rejected until there is another. ([#5194](https://github.com/neokapi/neokapi/pull/5194), [#5198](https://github.com/neokapi/neokapi/pull/5198), [#5244](https://github.com/neokapi/neokapi/pull/5244))
- **What is left out.** The pull request lists each file that isn't delivered, with the reason. A file needs its original on the tracked branch, unless its format has keys, such as JSON or PO, and the translated file is there already. Formats that can't be written back, such as MO, images, audio and video, aren't delivered. ([#5178](https://github.com/neokapi/neokapi/pull/5178))

### Preferred and forbidden terms wait for review

A pushed term rule that prefers, forbids or marks a competitor's name takes effect after another member approves it, also when the author manages terms. The owner of a workspace with no other member approves their own. ([#4750](https://github.com/neokapi/neokapi/pull/4750), [#4642](https://github.com/neokapi/neokapi/pull/4642), [#4666](https://github.com/neokapi/neokapi/pull/4666))

A word that people correct often enough becomes a suggestion for review and no longer a rule at once. ([#4768](https://github.com/neokapi/neokapi/pull/4768))

Taking away a rule waits for review too. That is so for a replacement, such as "write “use”, not “utilize”", when you remove it on the term's page or in a checkout, and for a change set that edits or removes a term. ([#5258](https://github.com/neokapi/neokapi/pull/5258), [#5253](https://github.com/neokapi/neokapi/pull/5253))

A term you remove and push leaves your project only; other projects that use it keep it. ([#5348](https://github.com/neokapi/neokapi/pull/5348))

### Rejecting a translation needs the permission to review

A reviewer's rejection now ends the wait for review: the translation leaves Review and its counts until a new draft or an edit replaces it. So rejecting takes the permission to review its language, in the web app, on the phone and in a push, and so does taking back a reviewer's decision. A member who may only translate can edit the text or leave a note. ([#5156](https://github.com/neokapi/neokapi/pull/5156))

- A push that carries such a rejection from somebody who may not review keeps the text, reports the decision it didn't take, and the text waits for a reviewer.
- A language with a rejected text isn't ready to ship. It counts as `pending`, and as `withheld` in `ship.json`, until the text has another translation or somebody approves the rejected one. ([#5204](https://github.com/neokapi/neokapi/pull/5204))

### Changing a voice takes the right in the whole workspace

A voice belongs to the whole workspace. To change one, a member needs the permission `manage_voice` in every project, without a limit to a brand, a product or a channel. A change by anybody else becomes a suggestion, and a member who has the permission decides. The page of a voice says so before they save. Which voice a stream or a collection follows is set as before. ([#5281](https://github.com/neokapi/neokapi/pull/5281))

### A translation waits when its rules can't be read

Before Bowrain drafts a text, it reads the voice, the terms and the settings that apply to it. When one of them can't be read, no draft is made, and Bowrain tries again. After the last attempt the job fails and says what it couldn't read. Before, it was drafted without them. ([#5281](https://github.com/neokapi/neokapi/pull/5281))

### Voice scores count for the present words only

A voice score counts when it belongs to the words as they are now and to the voice that applies where the text sits. After an edit or a change of the voice, **Approve all that pass** leaves a text out until the server has judged it again. The page shows how many are "not checked yet". ([#5147](https://github.com/neokapi/neokapi/pull/5147))

- A language whose voice was deleted, or holds an invalid rule, isn't published until you bind a voice that works.
- The on-brand rate shows 100% only when every judged text passes.
- The averages count each translation once, as it is now. 1.4.0 counted every draft, so a text drafted three times counted three times. ([#5160](https://github.com/neokapi/neokapi/pull/5160))

### Features that are gone

- **@bravo.** The chat assistant, its API under `/api/v1/<workspace>/bravo`, its `BOWRAIN_AGENT_*` variables and the MCP tool `execute_script` are removed. Your own agent can work through the MCP server. ([#4991](https://github.com/neokapi/neokapi/pull/4991))
- **Experiments.** The what-if and pilot screens are removed, and their API routes stay. ([#5007](https://github.com/neokapi/neokapi/pull/5007))
- **Public, Shared and Private for a stream.** A stream is open to everyone who can open the project, as it was before. The API no longer answers `visibility` and `shared_with`, and ignores them in a request. ([#5132](https://github.com/neokapi/neokapi/pull/5132), [#5240](https://github.com/neokapi/neokapi/pull/5240))
- **Selecting several translations of a file to review.** **Approve all that pass** takes its place, for one document, collection or language. ([#5091](https://github.com/neokapi/neokapi/pull/5091))
- **The summary above a project's files.** The chart of completion by language, and the format and number of blocks of each file, are gone. The list under **Content** shows each document's share per language. ([#5187](https://github.com/neokapi/neokapi/pull/5187))
- **The old overview.** The word and file counts on a project's card, the voice score, the latest run and **Run on everything** are gone, and so are the activity and task menus in the top bar. **Content** counts per document, and the review plan has **Check the source text**. The plan opens from Review. Rename or archive a project in its settings. ([#5330](https://github.com/neokapi/neokapi/pull/5330))
- **Locale demand** is removed. ([#5010](https://github.com/neokapi/neokapi/pull/5010))
- **The Pulse status app** and `BOWRAIN_PULSE_ENABLED` are removed. ([#4926](https://github.com/neokapi/neokapi/pull/4926), [#4944](https://github.com/neokapi/neokapi/pull/4944))
- **Offline editing in Bowrain Desktop.** The desktop app now shows the same workspace as the browser and needs a connection. ([#4353](https://github.com/neokapi/neokapi/pull/4353), [#4369](https://github.com/neokapi/neokapi/pull/4369))
- **Publish for a connector.** The button, the route `POST /api/v1/<workspace>/connectors/<id>/publish`, the gRPC call `PushContent` and the MCP tool `connector_push` are removed. They sent the source text back and never a translation. Bowrain reads WordPress, HubSpot and Figma, and [a script can take the translations from Bowrain](https://bowrain.cloud/docs/server/connectors#taking-translations-out). A repository still gets its translations as a pull request. ([#5155](https://github.com/neokapi/neokapi/pull/5155))
- **The `auto_translate_new_locale` automation.** An added language is drafted without it. ([#4543](https://github.com/neokapi/neokapi/pull/4543))

### Git connectors use https

A connector with an `ssh`, `git://` or `git@host:path` address fails. Change it to the `https` form. An address on a private or local network is refused. ([#4837](https://github.com/neokapi/neokapi/pull/4837))

### A repository feeds one project through the GitHub App

The GitHub setup refuses a repository that another project of the workspace has connected, and names that project when you may manage its connectors. Remove the connector there first. ([#5068](https://github.com/neokapi/neokapi/pull/5068))

### More translations fail a check

A run fails a translation that breaks a term rule in `kapi.yaml`, unless the rule is marked `advisory: true`, and one that drops or changes a code span. ([#4863](https://github.com/neokapi/neokapi/pull/4863), [#4786](https://github.com/neokapi/neokapi/pull/4786))

Bowrain fails what `kapi check` fails. That adds a translation that lost or gained a placeholder, one that breaks a required pattern, and one that is the same text as its source. After the upgrade the server checks every translation again, and a language can go from Translated to Pending for texts nobody touched. Approve a name that is right as it is, or keep it as a term that stays the same in every language. A number, an address or code on its own passes. ([#5249](https://github.com/neokapi/neokapi/pull/5249), [#5337](https://github.com/neokapi/neokapi/pull/5337))

A site that reads the server's `ship.json` leaves a language out while one of its translations lacks a placeholder. A text that is the same as its source keeps the language in the list. ([#5249](https://github.com/neokapi/neokapi/pull/5249))

A translation somebody emptied counts as not translated, and the next run writes a draft of it. It counted as translated before. An empty original, as in `"suffix": ""`, has nothing to translate and no longer counts anywhere. It kept its language on Pending before, because no run could translate it. ([#5249](https://github.com/neokapi/neokapi/pull/5249))

### A published bundle leaves out translations that fail a check

When Bowrain builds a bundle for content delivery, it checks every translation with the rules in force at that moment: placeholders, terms, the voice and length limits. A translation that fails stays out of the bundle, and a site that reads the bundle shows the original text there. A published language can therefore cover less after the next change, also for texts nobody edited. Correct the translation, and the next bundle has it. `held_by.checks` in the bundle's ship record says how many are left out. ([#5359](https://github.com/neokapi/neokapi/pull/5359))

If the voice of a project or a collection no longer exists, Bowrain publishes nothing new for the project, and the last bundle stays until you choose another voice. ([#5359](https://github.com/neokapi/neokapi/pull/5359))

### Roles and tokens

- Only an owner can make or change an owner, and a workspace always keeps one. ([#4766](https://github.com/neokapi/neokapi/pull/4766))
- Checkout, the customer portal and buying credits need the owner. An owner's token needs a scope that manages the workspace, and one with the scope `read`, `translate`, `review` or `manage` gets 403. ([#5089](https://github.com/neokapi/neokapi/pull/5089))
- An API token works only in the workspace it was created in. Create one for each workspace. ([#4797](https://github.com/neokapi/neokapi/pull/4797))
- A role or token can't grant more than its author holds. ([#4758](https://github.com/neokapi/neokapi/pull/4758), [#4760](https://github.com/neokapi/neokapi/pull/4760))
- Whoever adds, changes or removes a member of a project or a team holds what they give and what they take away: the permissions, the languages and the region. The same holds for what the person has afterwards from their workspace role. ([#5152](https://github.com/neokapi/neokapi/pull/5152), [#5159](https://github.com/neokapi/neokapi/pull/5159))
- A member who manages the terms of one region, such as a brand, changes them at once. A change that reaches a term outside it waits as a suggestion, from the web, a push, a change set and an assistant alike. Merging a change set with such an edit answers 403 with the code `terms_decided_by_others`, and nothing of it is merged. ([#5254](https://github.com/neokapi/neokapi/pull/5254))
- Whoever approves, rejects or discards a change to the terms manages every term in it, wherever the term applies. A change of two brands waits for somebody who manages both, so send the edits of each brand as a change of their own. The owner approves alone only what no other member may approve, and Activity says so. ([#5260](https://github.com/neokapi/neokapi/pull/5260))
- A change that was sent for review takes no more edits. ([#5260](https://github.com/neokapi/neokapi/pull/5260))
- A token limited to a language or a region can't set a workspace role or invite anybody. ([#5159](https://github.com/neokapi/neokapi/pull/5159))
- A role that somebody has in a project or a team can't be deleted. ([#5159](https://github.com/neokapi/neokapi/pull/5159))
- Making a deny rule needs the right to change the workspace role of everybody it binds. Removing one needs the permissions these people have afterwards, and changing a role needs the ones it holds before and after. A rule that binds an owner, and the owner's role itself, are for an owner to change. An owner's role always keeps the permission to manage members. ([#5171](https://github.com/neokapi/neokapi/pull/5171))

### API clients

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
- The `data` of an activity no longer holds `workspace_slug`. ([#5200](https://github.com/neokapi/neokapi/pull/5200))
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
- Merging a stream that has no parent, or whose parent has moved on, answers 409 with the reason. It answered 500. ([#5188](https://github.com/neokapi/neokapi/pull/5188))
- `GET /api/v1/projects/<project>/ship.json` answers 404 for a stream the project doesn't have. It can answer 503 with `Retry-After` while the server judges a project for the first time. ([#5147](https://github.com/neokapi/neokapi/pull/5147))
- `POST /api/v1/<workspace>/<project>/context/redraft` answers 409 where no draft would be made, 403 for a restricted or published text the caller may not change, and 503 where that can't be read. ([#5156](https://github.com/neokapi/neokapi/pull/5156))
- `GET /api/v1/<workspace>/<project>/voice/<stream>/scores` and `/scores/<language>` are removed. `GET …/voice/<stream>/summary` gives the scores by language and voice, and how many translations wait for one. ([#5160](https://github.com/neokapi/neokapi/pull/5160))
- The server keeps the `X-Request-ID` of a request when it has 1 to 64 letters, digits, `.`, `_` or `-`. It replaces any other with an id of its own, which the answer names. ([#5162](https://github.com/neokapi/neokapi/pull/5162))
- A provider configuration needs its API key again when its type or address changes, and answers 400 for an unknown type. ([#4955](https://github.com/neokapi/neokapi/pull/4955), [#4801](https://github.com/neokapi/neokapi/pull/4801))
- `POST /api/v1/<workspace>/connectors` adds a connector and never replaces one. It answers 409 for an id in use, and when the project has connected the same repository, site, file or account. Change a connector with `PUT /api/v1/<workspace>/connectors/<id>`. ([#5068](https://github.com/neokapi/neokapi/pull/5068))
- A connector needs its credentials again when its address moves to another scheme, host or port. ([#5062](https://github.com/neokapi/neokapi/pull/5062))
- A task can be given only to a member who may view its project. Creating, changing or assigning one for anybody else answers 422. ([#5074](https://github.com/neokapi/neokapi/pull/5074))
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
- The socket of an open document, `GET /api/v1/<workspace>/<project>/collab/<document>`, passes on who is there and the text each person selected. It drops document messages and what else a client says about itself. ([#5129](https://github.com/neokapi/neokapi/pull/5129))
- A review card and its copies have `place`, with `title`, `cell` and `key`, instead of `key`. ([#5360](https://github.com/neokapi/neokapi/pull/5360))
- Asset uploads need the content's SHA-256. A request without it gets 426. ([#4753](https://github.com/neokapi/neokapi/pull/4753))
- A source proposal can have the status `settled`: somebody wrote the wording it asked for. Deciding on it answers 409, as it does for one that is already approved or rejected. ([#5090](https://github.com/neokapi/neokapi/pull/5090))
- The voice correction response has `proposed` in place of `auto_promoted`. ([#4768](https://github.com/neokapi/neokapi/pull/4768))
- `GET /api/v1/<workspace>/<project>/preview/<item>` with a `locale` returns that language, and 404 for a language the project doesn't write. ([#5025](https://github.com/neokapi/neokapi/pull/5025))
- The list of a project's members needs the permission to view its content. ([#5037](https://github.com/neokapi/neokapi/pull/5037))
- Every read needs a permission. Reading a project, or what the projects share, such as the connectors, voice profiles and activity, needs the permission to view content. Without it, an address that names the project answers 403. A job, task, connector or memory entry of that project answers 404, as one that doesn't exist does. ([#4792](https://github.com/neokapi/neokapi/pull/4792), [#5058](https://github.com/neokapi/neokapi/pull/5058))
- A project's extraction settings and its AI usage need the permission to manage the project. Invoices are for the workspace's owner. ([#5058](https://github.com/neokapi/neokapi/pull/5058))

## Other changes

**Permissions**

- Each route, MCP tool and event stream checks what the caller may do in the project it acts on. A record of another project answers 404, as a record that doesn't exist does. ([#4760](https://github.com/neokapi/neokapi/pull/4760), [#4759](https://github.com/neokapi/neokapi/pull/4759), [#4732](https://github.com/neokapi/neokapi/pull/4732), [#4785](https://github.com/neokapi/neokapi/pull/4785), [#4735](https://github.com/neokapi/neokapi/pull/4735), [#4703](https://github.com/neokapi/neokapi/pull/4703))
- A flow and every tool job keep approved translations. Drafting an approved translation again needs permission to review its language. ([#4775](https://github.com/neokapi/neokapi/pull/4775))
- Under a policy that blocks approving your own work, you can't approve your wording after a push copies it to another file. ([#4772](https://github.com/neokapi/neokapi/pull/4772))
- The lists of projects, tasks, activity, jobs and connectors, and their counts, hold the projects whose content you may view. So do the live updates of an open page, which follow a change to your access within 30 seconds. ([#5074](https://github.com/neokapi/neokapi/pull/5074))
- Over the MCP server and gRPC, a project whose content you may not view isn't found by id, by name or in a list. You see the change sets that concern only what you may view. ([#5089](https://github.com/neokapi/neokapi/pull/5089))
- An API token limited to one project, with the scope `project:<id>:*`, reads that project's lists, counts and live updates, and nothing else of the workspace. ([#5058](https://github.com/neokapi/neokapi/pull/5058), [#5074](https://github.com/neokapi/neokapi/pull/5074))
- API tokens can call the MCP server. ([#4193](https://github.com/neokapi/neokapi/pull/4193))

**Suggestions**

- A suggested change to a voice is a question about that voice, with each field before and after. Accepting it changes the voice for every project of the workspace, and needs the permission to manage voices in the workspace. If the voice changes while you read, the page shows the question again. ([#5082](https://github.com/neokapi/neokapi/pull/5082))
- A wording you suggested for a text closes by itself when somebody writes exactly that wording. You are told who wrote it, or that a reviewer approved or rejected it, with the reason. ([#5090](https://github.com/neokapi/neokapi/pull/5090))
- A wording you suggest for a source text keeps the formatting and the variables of the text. ([#5104](https://github.com/neokapi/neokapi/pull/5104))
- A key that you hold down on a suggestion decides that one, and no longer the next ones too. ([#5133](https://github.com/neokapi/neokapi/pull/5133))
- The card of a suggested term says whether to write or avoid the word, and in which language. ([#5326](https://github.com/neokapi/neokapi/pull/5326))
- The card of a suggested term names the member who wrote it, whether the term came from the app, the API or a push. ([#5182](https://github.com/neokapi/neokapi/pull/5182))
- The card of a translation that Bowrain proposes for a term shows its other forms too, such as the plural. Change or remove them before you keep it. When you keep a wording of your own, add its forms yourself. If you don't manage the terms of every project the term is used in, the button says **Suggest**, and your wording goes to somebody who does. ([#5205](https://github.com/neokapi/neokapi/pull/5205))
- What the same assistant suggests in several sessions is one question, and one answer settles it. Bowrain no longer asks about terms that arrived with a pull. ([#5082](https://github.com/neokapi/neokapi/pull/5082))

**Reading a text**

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
- The server says who has a document open in the editor, with the name and picture of their account. Somebody who arrives or leaves shows at once, and no longer after up to 30 seconds. People on another stream aren't shown. ([#5129](https://github.com/neokapi/neokapi/pull/5129))

**Pushes and runs**

- Claiming a project puts it in a workspace you own, and you can review in it at once. A claim that fails part way can be made again. ([#5143](https://github.com/neokapi/neokapi/pull/5143))
- A sign-in that fails says what happened: you cancelled it, it expired, your email address isn't verified, or two clocks disagree. ([#5165](https://github.com/neokapi/neokapi/pull/5165))
- An email shows names, titles and texts the way they were typed. ([#5176](https://github.com/neokapi/neokapi/pull/5176), [#5179](https://github.com/neokapi/neokapi/pull/5179))
- A push that is refused says why with a stable code. One that is slowed down says when to try again. ([#4807](https://github.com/neokapi/neokapi/pull/4807), [#4806](https://github.com/neokapi/neokapi/pull/4806))
- A push keeps the notes and marks people put on a sentence, also when the sentence changes. So does a connector that reads its pages again. ([#5016](https://github.com/neokapi/neokapi/pull/5016))
- The approval of an original text stays when a push, an upload or a fetch sends the same text again. In 1.4.0 it was lost, for example after an edit to another text of the file. ([#5358](https://github.com/neokapi/neokapi/pull/5358))
- A status written in a bilingual file is not taken as an approval. ([#4774](https://github.com/neokapi/neokapi/pull/4774))
- An approval counts for the wording, file and variant it was made on. One that doesn't say which wording it is about counts for none. A rejection that doesn't say so holds its text back until somebody writes another translation or decides again. ([#4685](https://github.com/neokapi/neokapi/pull/4685), [#4686](https://github.com/neokapi/neokapi/pull/4686), [#5219](https://github.com/neokapi/neokapi/pull/5219))
- When a document holds the same text more than once, each keeps its own translation and decision after a push. When Bowrain can't tell which one a decision belongs to, the push names it, and the text waits for a person. ([#5302](https://github.com/neokapi/neokapi/pull/5302), [#5363](https://github.com/neokapi/neokapi/pull/5363))
- A push over a file with more than 65,535 texts is stored, and a push that takes longer than 15 minutes is no longer reported as failed while it goes on. ([#5257](https://github.com/neokapi/neokapi/pull/5257))
- A canceled run stops, and the next one takes up what it left. ([#4862](https://github.com/neokapi/neokapi/pull/4862))
- A run reports what it drafted with AI, what it recycled and what was there already. ([#4813](https://github.com/neokapi/neokapi/pull/4813))
- Files translated into several languages at once keep the voice score and the translation candidates of every language. Before, two languages drafted at the same time could lose both, and an approved translation could be drafted again without need. ([#5121](https://github.com/neokapi/neokapi/pull/5121))
- A pause that an AI provider asks for holds back that provider's key only. ([#4811](https://github.com/neokapi/neokapi/pull/4811))

**Connectors**

- Two projects can connect repositories of the same name. In 1.4.0 the second connector replaced the first. ([#5068](https://github.com/neokapi/neokapi/pull/5068))
- Each workspace has its own checkout of a repository, and a connector's token goes only to the host of its address. ([#5049](https://github.com/neokapi/neokapi/pull/5049))

**Bowrain Desktop and the phone**

- Choose the server when you sign in, or set it for your organization with the managed preference `ServerURL` of `io.github.neokapi.bowrain`. `KAPI_SERVER_URL` replaces `BOWRAIN_SERVER_URL`. ([#4365](https://github.com/neokapi/neokapi/pull/4365), [#4367](https://github.com/neokapi/neokapi/pull/4367), [#4369](https://github.com/neokapi/neokapi/pull/4369))

- **Settings** in Bowrain Desktop shows the license texts of the app and of the software in it. ([#5230](https://github.com/neokapi/neokapi/pull/5230))

**Hosting**

- The GitHub App needs `GITHUB_APP_CLIENT_ID` and `GITHUB_APP_CLIENT_SECRET`. Without them nobody can connect it. ([#4327](https://github.com/neokapi/neokapi/pull/4327))
- New settings for the worker: `BOWRAIN_TRANSLATION_CONCURRENCY` (16 by default) and `BOWRAIN_WORKSPACE_SHARE` (0.5). ([#4521](https://github.com/neokapi/neokapi/pull/4521), [#4536](https://github.com/neokapi/neokapi/pull/4536))
- The server keeps the terms of its projects in memory up to 64 MB in all and 32 MB for one project. The terms of a larger project are read from the database for every check, and the log says so once. ([#5168](https://github.com/neokapi/neokapi/pull/5168))
- The server's log leaves out the values in an address, such as search words and one-time codes. `request.query` holds the names only. ([#5046](https://github.com/neokapi/neokapi/pull/5046))
- A canceled request stops its query in PostgreSQL. ([#4552](https://github.com/neokapi/neokapi/pull/4552))
- A panic in background work is logged and ends only that round. A run that panics three times in a row stops and says so. ([#4696](https://github.com/neokapi/neokapi/pull/4696), [#4793](https://github.com/neokapi/neokapi/pull/4793), [#4941](https://github.com/neokapi/neokapi/pull/4941))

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
