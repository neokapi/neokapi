# Bowrain 1.6.0-rc1

_Changes since [`bowrain-v1.5.1`](https://github.com/neokapi/neokapi/releases/tag/bowrain-v1.5.1)._

Editors take care of the voice and the terms, one paid plan replaces two, your own AI key covers more work, and the phone app has a layout for the iPad.

## What is new

### Editors

An **editor** may change the voice and the terms. The word replaces "custodian", and there is a project role with that name: an editor can view, translate and review, and change the terms and the voice. You can limit the role to a part of the content, such as one brand. The owner and the admins are editors too.

After a push, review tasks go first to people who are not editors. If there are none, they go to the editors of that part, and then to the owners. ([#5579](https://github.com/neokapi/neokapi/pull/5579))

### One paid plan, for each editor

**Team** replaces Pro and Team. It costs $20 a month for each editor, plus VAT, and starts with one. Each editor adds 3M AI credits a month, which the whole workspace shares. Everyone who only translates, reviews or reads is free. The first workspace of a new account has the features of Team for 14 days, without a card. ([#5566](https://github.com/neokapi/neokapi/pull/5566))

| | Free | Team | Enterprise |
| --- | --- | --- | --- |
| Editors | The owner | As many as you pay for | No limit |
| AI credits | 200K once | 3M a month for each editor | No limit |

The owner does everything on the page **Billing**: pay, add an editor, change the card, buy credits, cancel, and open an invoice. Before a change, the page shows what you pay today and each month. A new editor costs only the days left in the month, and the credits for those days come at once.

On bowrain.cloud, payment is not switched on yet.

### Your own AI key for terms and every draft

When a workspace has its own AI key, reading new content for terms, proposing terms, and every kind of draft run on that key. They use no credits, and they also run when the workspace has none left. If the key fails, the work stops with the reason. It never moves to Bowrain's AI. A context scan that somebody starts still uses Bowrain's AI. ([#5565](https://github.com/neokapi/neokapi/pull/5565), [#5581](https://github.com/neokapi/neokapi/pull/5581))

### Usage data, only after a yes

After you sign in, a strip at the top of the page has one question: may Bowrain send which pages and functions you use? The data is linked to the number of your account, without your name or email address. Your texts, file names and project names are never sent. You can change your answer in the settings of your account at any time, and it counts for the web app, the desktop app, the phone app, kapi and your agents.

Until now, Bowrain sent this data without a question, with your name and email address. [Security and privacy](https://bowrain.cloud/docs/server/security-and-privacy#analytics) lists everything that is sent. ([#5584](https://github.com/neokapi/neokapi/pull/5584), [#5585](https://github.com/neokapi/neokapi/pull/5585))

## Phone app

These changes come with the next version in the App Store.

- **iPad.** Two columns when the window is wide enough: the document beside the card you review, and a list beside what you open from it. ([#5538](https://github.com/neokapi/neokapi/pull/5538))
- **More cards without a connection.** The app loads the next cards with their documents ahead, more on Wi-Fi than on mobile data. ([#5535](https://github.com/neokapi/neokapi/pull/5535))
- **Links while you are signed out** open the sign-in. In 1.5.1 the screen stayed empty. ([#5570](https://github.com/neokapi/neokapi/pull/5570))
- **One picture while a screen loads.** The first load shows the outline of what comes, and never a spinning wheel in its place. A refresh in the background shows nothing. ([#5591](https://github.com/neokapi/neokapi/pull/5591))

## Fixed

- **Connectors and redaction.** A sync from GitHub or GitLab stops when the project has redaction rules, as `kapi push` does, because the server stores the text it gets. The connection shows the reason. What is stored already stays. ([#5560](https://github.com/neokapi/neokapi/pull/5560))
- **Pull request comments.** The report counts only files that are content of the project. It reads each one with the settings of the `kapi.yaml` in the pull request, so it no longer lists headings that have not changed. A file under a redaction rule is not read, also when it was moved or renamed. ([#5575](https://github.com/neokapi/neokapi/pull/5575), [#5578](https://github.com/neokapi/neokapi/pull/5578))
- **After an update of Bowrain,** the web app loads the current texts of your language, and a tab that was open keeps working. The first page is in your language, too. ([#5574](https://github.com/neokapi/neokapi/pull/5574))
- **A link that became an anchor.** Such a text can be translated again. In 1.5.1 the job for the whole file failed. ([#5543](https://github.com/neokapi/neokapi/pull/5543))
- **Signed in, and still at the sign-in page.** After a while without use, the web app opened the sign-in although your session was still valid. It now renews the session first. ([#5594](https://github.com/neokapi/neokapi/pull/5594))
- **Review tasks of a push with several brands.** Each brand gets its own reviewers. In 1.5.1, a reviewer of one brand could take the place of the people of another. ([#5592](https://github.com/neokapi/neokapi/pull/5592))
- **Members and roles.** Removing a member also removes their roles in the projects. A role keeps its place in the list when you edit it, and a new project member has their name at once. ([#5555](https://github.com/neokapi/neokapi/pull/5555), [#5592](https://github.com/neokapi/neokapi/pull/5592))

## Your own server

- **`BOWRAIN_PUBLIC_SITE_URL`** now lets that website read only whether the visitor is signed in. ([#5557](https://github.com/neokapi/neokapi/pull/5557))
- **Plans.** Set `BOWRAIN_WORKSPACE_PLAN: enterprise` in your `compose.yaml` when you update, so that every workspace stays without limits. Without it, a workspace on a server without Stripe is on Free after its trial. See [Backup and update](https://bowrain.cloud/docs/server/backup-and-update). ([#5566](https://github.com/neokapi/neokapi/pull/5566))
- **Payment with Stripe.** `STRIPE_PUBLISHABLE_KEY` turns on the payment form in the Billing page, and `STRIPE_PRO_PRICE_ID` has no effect any more. Managed Payments must be on in the Stripe account. The first subscription starts in Stripe's form, and Stripe adds the VAT. ([#5566](https://github.com/neokapi/neokapi/pull/5566))
- **Stripe.** Each workspace keeps one subscription. `stripe-provision` also sets up the customer portal. ([#5564](https://github.com/neokapi/neokapi/pull/5564))
- **Names in the API.** `GET /:ws/profiles` returns `editors` with `own` and `everywhere` in place of `custody`. ([#5579](https://github.com/neokapi/neokapi/pull/5579))
- **Your own accounts in the usage data.** On the page **Users** of the admin site you can mark an account as internal, and its events then have the property `$internal_or_test_user`. ([#5595](https://github.com/neokapi/neokapi/pull/5595))
- **Migrations** run at the first start. The one for editors adds the new role to the workspaces that exist.
