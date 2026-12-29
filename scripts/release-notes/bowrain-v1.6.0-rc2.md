# Bowrain 1.6.0-rc2

_Changes since [`bowrain-v1.5.1`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.5.1)._

Editors take care of the voice and the terms, one paid plan replaces two, your own AI key covers more work, large projects open faster, and the phone app has a layout for the iPad.

**Changed since rc1.** If you tried `bowrain-v1.6.0-rc1`, these are new:

- A trial of 14 days replaces the plan Free ([#5671](https://github.com/neokapi/neokapi/pull/5671), [#5681](https://github.com/neokapi/neokapi/pull/5681)). If you run your own server, read **Plans** under "Your own server" before you update. The value `free` of `BOWRAIN_WORKSPACE_PLAN` is gone, and a server that still has it does not start ([#5727](https://github.com/neokapi/neokapi/pull/5727)).
- The first import from GitHub or GitLab waits for you ([#5691](https://github.com/neokapi/neokapi/pull/5691)), and names and terms are read from the files that a sync changed ([#5600](https://github.com/neokapi/neokapi/pull/5600)).
- **Drop** for a rule of the voice in Review ([#5663](https://github.com/neokapi/neokapi/pull/5663)).
- An approval counts only for the original you read ([#5724](https://github.com/neokapi/neokapi/pull/5724)).
- Word rules apply to translations as in `kapi check`, also in the regions of a language and after an import of terms ([#5699](https://github.com/neokapi/neokapi/pull/5699)).
- Large projects open faster, "Run now" shows its numbers at once, and the credits before a run are close to what it uses ([#5637](https://github.com/neokapi/neokapi/pull/5637), [#5729](https://github.com/neokapi/neokapi/pull/5729), [#5676](https://github.com/neokapi/neokapi/pull/5676)).
- In the phone app: two columns on the iPad in Review, Content and Pages, and buttons that stay above the tab bar ([#5633](https://github.com/neokapi/neokapi/pull/5633), [#5674](https://github.com/neokapi/neokapi/pull/5674), [#5702](https://github.com/neokapi/neokapi/pull/5702)).

## What is new

### Editors

An **editor** may change the voice and the terms. The word replaces "custodian", and there is a project role with that name: an editor can view, translate and review, and change the terms and the voice. You can limit the role to a part of the content, such as one brand. The owner and the admins are editors too.

After a push, review tasks go first to people who are not editors. If there are none, they go to the editors of that part, and then to the owners. ([#5579](https://github.com/neokapi/neokapi/pull/5579))

### One paid plan, for each editor

**Team** replaces Pro and Team. It costs $20 a month for each editor, plus VAT, and starts with one. Each editor adds 3M AI credits a month, which the whole workspace shares. Everyone who only translates, reviews or reads is free. ([#5566](https://github.com/neokapi/neokapi/pull/5566))

| | Team | Enterprise |
| --- | --- | --- |
| Editors | As many as you pay for | No limit |
| AI credits | 3M a month for each editor | No limit |
| Projects | No limit | No limit |

The owner does everything on the page **Billing**: pay, add an editor, change the card, buy credits, cancel, and open an invoice. Before a change, the page shows what you pay today and each month. A new editor costs only the days left in the month, and the credits for those days come at once. You need a seat for each editor. When you choose fewer seats, they start with the next month, but the smaller number counts at once when you add an editor. ([#5615](https://github.com/neokapi/neokapi/pull/5615), [#5629](https://github.com/neokapi/neokapi/pull/5629))

### A trial in place of the plan Free

Your first workspace starts with 14 days of Team and 200K AI credits, without a card. After the trial, the workspace is read-only until the owner subscribes, and a line above every page shows it. You can still read, search, download and export everything, and `kapi pull` works. Nothing is deleted. A further workspace needs a subscription before its first change. ([#5671](https://github.com/neokapi/neokapi/pull/5671), [#5681](https://github.com/neokapi/neokapi/pull/5681))

The owner can hand a workspace over to another member in one step, under **People**. This works on every plan, and also in a read-only workspace. ([#5645](https://github.com/neokapi/neokapi/pull/5645), [#5727](https://github.com/neokapi/neokapi/pull/5727))

**On bowrain.cloud, payment is not open yet.** Until it is, every workspace that was on Free has the features of Team, and no trial ends. When payment opens, each trial has at least 14 days from that day.

### Your own AI key for terms and every draft

When a workspace has its own AI key, reading new content for terms, proposing terms, and every kind of draft run on that key. They use no credits, and they also run when the workspace has none left. If the key fails, the work stops with the reason. It never moves to Bowrain's AI. A context scan that somebody starts still uses Bowrain's AI. ([#5565](https://github.com/neokapi/neokapi/pull/5565), [#5581](https://github.com/neokapi/neokapi/pull/5581))

### The first import from GitHub or GitLab waits for you

When you connect a repository, Bowrain imports its files and shows how many files and texts there are, and about how many credits their translation needs. You choose **Translate now** or **Later**. In 1.5.1 the whole repository was translated at once, before anybody had seen a number. Without credits, you can start when content memory has some of the texts, and the rest follows when there are credits again.

After **Later**, the question stays on **Home** and under **Connections** in the settings. What you push after the first import is translated by itself, unless your project waits for you. A push that changes a file of the first import translates that file alone. See [The first import](https://bowrain.cloud/docs/server/connectors/github#first-import). ([#5691](https://github.com/neokapi/neokapi/pull/5691), [#5706](https://github.com/neokapi/neokapi/pull/5706))

### Names and terms from a connected repository

After a sync from GitHub or GitLab, an AI reads the files that changed and suggests the names and terms it finds, as after `kapi push`. In 1.5.1 this did not start after a sync. It uses your credits, or your own AI key.

**Translate now** starts this for the files of the first import too. A sync with more than 50 changed files waits for you: **Home**, and **Connections** in the settings, show how many files are not read, with the button **Read them**. See [Names and terms in the files](https://bowrain.cloud/docs/server/connectors/github#names-and-terms). ([#5600](https://github.com/neokapi/neokapi/pull/5600), [#5691](https://github.com/neokapi/neokapi/pull/5691))

### Drop a rule of the voice in Review

A card in **Review** for a rule of the voice now has **Drop** beside **Keep**. It removes the rule from the voice in every project that uses it, and you can undo it. The reason you write is in the history of the voice and in the feed. When you cannot drop a rule, the card shows why. ([#5663](https://github.com/neokapi/neokapi/pull/5663))

### An approval counts only for the original you read

When the original of a translation has changed, the translation waits for a look at both texts. **Approve all that pass** leaves it out and shows how many there are, under **Original changed since**. In 1.5.1 such a translation could be approved without anybody seeing the new original. In the phone app, the card shows that the original changed, and a decision you made without a connection comes back when the original has changed since. ([#5724](https://github.com/neokapi/neokapi/pull/5724))

### Your terms count for every translation

Bowrain now applies the word rules of your terms as `kapi check` does. The examples use "cart", in French "panier", with "panier d'achat" as a word to avoid.

- A word to avoid in French also applies in Canadian French (`fr-CA`).
- A word to avoid also counts in a language where you have not set the right word yet. In 1.5.1 Bowrain did not check such a language at all. ([#5744](https://github.com/neokapi/neokapi/pull/5744))
- A term you retired is reported in **Review**, with the word to use instead. The translation still passes.
- After an import of terms, the approved translations are checked again. One that uses a word to avoid goes back to **Review**.
- "panier" inside "panier d'achat" no longer counts as the right word.

**After the update,** a language with such a word in a translation that is already published is held back until the translation is corrected. After an import, drafts that fail the new terms can be written again, and that uses credits. ([#5699](https://github.com/neokapi/neokapi/pull/5699))

### Pages of a large project open faster

In our test, the server had a document with 1,147 texts ready in 0.2 seconds, where it needed 5.5 seconds before. The list of projects took 0.05 seconds in place of 0.25. ([#5637](https://github.com/neokapi/neokapi/pull/5637), [#5638](https://github.com/neokapi/neokapi/pull/5638))

A run in a large project also starts sooner. In our test with 44,000 texts, the first check of the original texts took 3.2 seconds instead of 7.4. After that, a run reads only the documents that have texts to translate. ([#5679](https://github.com/neokapi/neokapi/pull/5679), [#5692](https://github.com/neokapi/neokapi/pull/5692))

**The credits shown before a run are now close to what the run uses.** In 1.5.1 the number was 5 to 47 times too low, because it counted only the original texts. Now it also counts the instructions, your voice and the translations. In our test, a run used 6% less than the estimate. A model that bills its reasoning uses more than the estimate. ([#5676](https://github.com/neokapi/neokapi/pull/5676))

The estimate also works for large projects, and it shows at once. For our project with 44,000 texts, "Run now" stopped with an error after 60 seconds before. Now the server keeps the numbers and shows them in less than 0.1 seconds. Only the first count of a project takes longer, 24 seconds in ours. When something changed since, you see the last numbers while the server counts again. ([#5649](https://github.com/neokapi/neokapi/pull/5649), [#5729](https://github.com/neokapi/neokapi/pull/5729)) It also leaves out the texts of collections that are not translated (`source_only: true`), so it no longer shows too many credits for them. ([#5659](https://github.com/neokapi/neokapi/pull/5659)) When the credits are used up, "Run now" and `kapi up` state that, instead of showing a number below zero. ([#5660](https://github.com/neokapi/neokapi/pull/5660))

A push also gets its list of texts faster: the server sends it compressed, 5.1 MB in place of 9.5 MB for our project with 44,000 texts. This works with every version of kapi. ([#5739](https://github.com/neokapi/neokapi/pull/5739))

### Usage data, only after a yes

After you sign in, a strip at the top of the page has one question: may Bowrain send which pages and functions you use? The data is linked to the number of your account, without your name or email address. Your texts, file names and project names are never sent. You can change your answer in the settings of your account at any time, and it counts for the web app, the desktop app, the phone app, kapi and your agents.

Until now, Bowrain sent this data without a question, with your name and email address. [Security and privacy](https://bowrain.cloud/docs/server/security-and-privacy#analytics) lists everything that is sent. ([#5584](https://github.com/neokapi/neokapi/pull/5584), [#5585](https://github.com/neokapi/neokapi/pull/5585))

## Phone app

These changes come with the next version in the App Store.

- **Review.** The card of a suggestion is short, and its buttons are always above the tab bar. Tap the card to open all of it. **Read it in the text** opens the first text with the words, and a rule of the voice has **Drop**. ([#5674](https://github.com/neokapi/neokapi/pull/5674))
- **iPad.** Two columns when the window is wide enough: the document beside the card you review, and a list beside what you open from it. A suggestion has the texts with its words beside it, and two arrows open the next ones. **Pages** has the page beside the list of pages. Content opens on the document you had open the last time. ([#5538](https://github.com/neokapi/neokapi/pull/5538), [#5633](https://github.com/neokapi/neokapi/pull/5633), [#5693](https://github.com/neokapi/neokapi/pull/5693), [#5702](https://github.com/neokapi/neokapi/pull/5702))
- **Undo on a page.** After **Undo**, a translation has its buttons again. In 1.5.1 it stayed "Decided". The numbers in the list of pages now follow your decisions. ([#5702](https://github.com/neokapi/neokapi/pull/5702))
- **A read-only workspace.** **Review** shows a line for each workspace that is read-only, with the reason. You can still read everything there. ([#5681](https://github.com/neokapi/neokapi/pull/5681))
- **More cards without a connection.** The app loads the next cards with their documents ahead, more on Wi-Fi than on mobile data. ([#5535](https://github.com/neokapi/neokapi/pull/5535))
- **Links.** While you are signed out, a link opens the sign-in. In 1.5.1 the screen stayed empty. A link to a document also opens its project. ([#5570](https://github.com/neokapi/neokapi/pull/5570), [#5633](https://github.com/neokapi/neokapi/pull/5633))
- **One picture while a screen loads.** The first load shows the outline of what comes, and never a spinning wheel in its place. A refresh in the background shows nothing. ([#5591](https://github.com/neokapi/neokapi/pull/5591))
- **The same numbers everywhere.** Home, **Review** and the review plan show the same counts, such as "3 suggestions · 3 terms missing in your languages". In 1.5.1 the plan counted all of them as "context cards", also those for other people, so the numbers differed. "1 of 120" counts every card of the deck. ([#5617](https://github.com/neokapi/neokapi/pull/5617))
- **Your last project from the start.** **Content** and **Context** open with it at once. In 1.5.1 they first showed "Open a project first" for a moment. The settings show the name of a language, such as "Norwegian Bokmål", in place of its code. ([#5623](https://github.com/neokapi/neokapi/pull/5623))
- **Sign out.** The app removes everything it kept for you from the phone, also when it is closed right after. Your choice of what to read on a card is removed too. ([#5742](https://github.com/neokapi/neokapi/pull/5742))

## Fixed

- **Emails about AI credits.** The owner gets one email when 80% of the monthly credits are used, and one when none are left. Now this also works when translations in the background use the credits, and each email comes once a month. ([#5689](https://github.com/neokapi/neokapi/pull/5689), [#5720](https://github.com/neokapi/neokapi/pull/5720))
- **A word that is only advice.** A translation with a word to avoid that is marked as advice now passes, as in `kapi check`: its language ships, and **Approve all that pass** includes it. The card in **Review** still shows the rule. In 1.5.1 Bowrain counted such a word as a fault, and a run drafted the text again. The same applies to a rule of the voice that does not fail. ([#5636](https://github.com/neokapi/neokapi/pull/5636))
- **While a page loads,** you see grey shapes in the form of its content, in place of a spinning wheel or "Loading...". The page no longer moves when the content is there, and a line such as "No teams yet" appears only when it is true. ([#5611](https://github.com/neokapi/neokapi/pull/5611), [#5632](https://github.com/neokapi/neokapi/pull/5632))
- **No credit limit, no balance.** For a workspace without a credit limit, `kapi up` and **Run now** showed a very large number as your credits. Now `kapi up` prints that there is no limit, and **Run now** shows only the credits that the run needs. ([#5641](https://github.com/neokapi/neokapi/pull/5641))
- **No credits shown where none are used.** For a workspace with its own AI key, `kapi up` and **Run now** showed a price in credits, although such a run uses none. Now they show that the run uses your own AI. They also show how many texts are left for a person, because AI could not draft them. ([#5664](https://github.com/neokapi/neokapi/pull/5664))
- **A run during an update of Bowrain** goes on and ends with the right numbers, its review tasks and its delivery. In 1.5.1 it could end with no languages, and `kapi up` showed a finished language as pending. ([#5658](https://github.com/neokapi/neokapi/pull/5658))
- **No credits left.** In the phone app, **Suggest a rewrite** no longer uses AI when the workspace has no credits, and the fixes that need no AI stay. In 1.5.1 it did, and the balance went below zero. **Run now** is off when the run would translate nothing. The message about used-up credits has a hint to buy more only on a server that sells them. ([#5695](https://github.com/neokapi/neokapi/pull/5695), [#5700](https://github.com/neokapi/neokapi/pull/5700), [#5731](https://github.com/neokapi/neokapi/pull/5731))
- **Without a workspace.** When you have left or deleted your last workspace, the start page has **Create a workspace** and **Sign out**. In 1.5.1 it had one sentence and no button. ([#5697](https://github.com/neokapi/neokapi/pull/5697))
- **A cancelled run of an automation** no longer stops the work on files that somebody pushed again since. ([#5694](https://github.com/neokapi/neokapi/pull/5694))
- **Usage on the Billing page** has its numbers and dates in the language of the app, and a name for each kind of AI work. In 1.5.1 some rows showed an internal name. ([#5635](https://github.com/neokapi/neokapi/pull/5635))
- **Connectors and redaction.** A sync from GitHub or GitLab stops when the project has redaction rules, as `kapi push` does, because the server stores the text it gets. The connection shows the reason. What is stored already stays. ([#5560](https://github.com/neokapi/neokapi/pull/5560))
- **Pull request comments.** The report counts only files that are content of the project. It reads each one with the settings of the `kapi.yaml` in the pull request, so it no longer lists headings that have not changed. A file under a redaction rule is not read, also when it was moved or renamed. ([#5575](https://github.com/neokapi/neokapi/pull/5575), [#5578](https://github.com/neokapi/neokapi/pull/5578))
- **After an update of Bowrain,** the web app loads the current texts of your language, and a tab that was open keeps working. The first page is in your language, too. ([#5574](https://github.com/neokapi/neokapi/pull/5574))
- **A link that became an anchor.** Such a text can be translated again. In 1.5.1 the job for the whole file failed. ([#5543](https://github.com/neokapi/neokapi/pull/5543))
- **Signed in, and still at the sign-in page.** After a while without use, the web app opened the sign-in although your session was still valid. It now renews the session first. ([#5594](https://github.com/neokapi/neokapi/pull/5594))
- **Review tasks of a push with several brands.** Each brand gets its own reviewers. In 1.5.1, a reviewer of one brand could take the place of the people of another. ([#5592](https://github.com/neokapi/neokapi/pull/5592))
- **Members and roles.** Removing a member also removes their roles in the projects. A role keeps its place in the list when you edit it, and a new project member has their name at once. ([#5555](https://github.com/neokapi/neokapi/pull/5555), [#5592](https://github.com/neokapi/neokapi/pull/5592))
- **Connect a repository.** The prompt for your agent is no longer cut off in a narrow window, and the page has more room on a phone. ([#5701](https://github.com/neokapi/neokapi/pull/5701))
- **A new month starts by itself.** The monthly credits of a paid workspace are added on the 1st, also when nobody opens the app. In 1.5.1, work that runs on a schedule stopped until somebody did. ([#5736](https://github.com/neokapi/neokapi/pull/5736))

## Your own server

- **`BOWRAIN_PUBLIC_SITE_URL`** now lets that website read whether the visitor is signed in, with their name, email address and picture, and nothing else. ([#5557](https://github.com/neokapi/neokapi/pull/5557))
- **Plans.** Set `BOWRAIN_WORKSPACE_PLAN: enterprise` in your `compose.yaml` when you update, so that every workspace stays without limits. Without it, every workspace is in a trial of Team without an end, because your server takes no payment. See [Backup and update](https://bowrain.cloud/docs/server/backup-and-update). ([#5566](https://github.com/neokapi/neokapi/pull/5566), [#5671](https://github.com/neokapi/neokapi/pull/5671))
- **Payment with Stripe.** The keys alone sell nothing: an administrator opens payment on the page **Platform** of the admin site. ([#5671](https://github.com/neokapi/neokapi/pull/5671)) `STRIPE_PUBLISHABLE_KEY` turns on the payment form in the Billing page, and `STRIPE_PRO_PRICE_ID` has no effect any more. Managed Payments must be on in the Stripe account. The first subscription starts in Stripe's form, and Stripe adds the VAT. ([#5566](https://github.com/neokapi/neokapi/pull/5566))
- **Stripe.** Each workspace keeps one subscription. `stripe-provision` also sets up the customer portal. ([#5564](https://github.com/neokapi/neokapi/pull/5564))
- **Names in the API.** `GET /:ws/profiles` returns `editors` with `own` and `everywhere` in place of `custody`. ([#5579](https://github.com/neokapi/neokapi/pull/5579))
- **Your own accounts in the usage data.** On the page **Users** of the admin site you can mark an account as internal, and its events then have the property `$internal_or_test_user`. ([#5595](https://github.com/neokapi/neokapi/pull/5595))
- **The admin site** shows an error when it cannot load a list. In 1.5.1 it showed "No users found." and similar. ([#5630](https://github.com/neokapi/neokapi/pull/5630))
- **The log.** When somebody leaves a page or stops a command, the open requests are one line each, with the status 499. In 1.5.1 they were errors. ([#5642](https://github.com/neokapi/neokapi/pull/5642))
- **After the update,** the server checks the stored translations again, because words that are only advice now pass, and a word to avoid applies in the regions of its language too. Until this is done, a language can show **not checked yet**. The check uses no AI. ([#5636](https://github.com/neokapi/neokapi/pull/5636), [#5699](https://github.com/neokapi/neokapi/pull/5699))
- **Migrations** run at the first start. The one for editors adds the new role to the workspaces that exist.
