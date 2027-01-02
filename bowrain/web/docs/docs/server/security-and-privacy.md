---
title: Security and privacy
sidebar_position: 20
description: Where your content is stored, who can read it, what is recorded, what is sent to AI providers and analytics, how to take your content out, and how to delete your account.
keywords: [security, privacy, data residency, audit log, OIDC, encryption, analytics, export, AI provider, bowrain]
---

# Security and privacy

For the person who has to approve Bowrain for a team. Each statement describes the released
software. Facts about Bowrain Cloud, the service we host, are marked as such.

| Question | Answer |
| --- | --- |
| Where is our content? | Bowrain Cloud: Amazon Web Services, `eu-north-1` (Stockholm). Your own server: [where you run it](/server/self-hosting) |
| Who can read it? | The members you invite, within [their roles](#access-control) |
| Is it used to train models? | No. Bowrain has no training pipeline |
| Which AI provider gets it? | The one behind Bowrain, or [your own](#bring-your-own-ai-keys). Content is sent only for an operation that uses AI |
| Can we see who did what? | Yes, in the [audit log](#the-audit-log) |
| Can we take our content out? | Yes, with your terms and approved wording, in [open formats](#your-content-ownership-and-export) |
| Can I delete my account? | Yes, [yourself](#delete-your-account) |
| Are you certified? | [Not at present](#compliance-and-questions) |

## Sign-in {#authentication}

On Bowrain Cloud, you need no password. You enter your email address, and then the code that
Bowrain sends to it. The same page is for a new account and for one you have.

| Instead of a code | How |
| --- | --- |
| A passkey: your fingerprint, face or screen lock | Add one when you sign up, or later in your account settings |
| A password | Choose **Sign in with a password**, if your account has one |

<details>
<summary>How a code is protected</summary>

- A code works once, for a few minutes, and only in the browser in which you asked for it.
- A sign-in ends after too many wrong codes. The codes that one address gets, and the tries
  for it, are limited by the hour and by the day.
- The page is the same for every address. It does not show whether an address has an account.

</details>

Bowrain signs people in with OpenID Connect (OIDC). On Bowrain Cloud, a managed identity
service does this. On your own server, you connect
[your own provider](/server/self-hosting), such as Keycloak, Okta or Azure AD.

| App | Where your session is kept |
| --- | --- |
| Web | Cookies that scripts in the page cannot read (HttpOnly, Secure, SameSite) |
| Desktop and kapi | The keychain of your operating system |

The apps reach the server over HTTPS. The people who operate Bowrain sign in through a separate identity
realm.

<details>
<summary>How sessions are protected</summary>

A session has a short-lived token and a longer-lived refresh token that changes on every
use. The server stores only a SHA-256 hash of each refresh token. Using an old one again
ends the whole session. The exception is a token used again within 30 seconds, which
happens when two apps share a sign-in: the server then issues another one, up to three in
all.

</details>

## Who can do what {#access-control}

Every project belongs to one workspace, and the server checks the workspace on every
request. Each member has a [role](/server/members-and-roles) in the workspace, and can have
a more exact one in a project, down to a language or a brand.

For stricter rules, an owner or admin can add [teams, deny
rules](/server/permissions#finer-control) and
[separation of duties](/server/members-and-roles#governance-controls), so that nobody
approves their own text. Changes to these are recorded in the audit log.

One thing is shared by design: the [content memory](/server/translation-memory#one-memory)
belongs to the whole workspace. Wording from one project can appear in another.

## The audit log {#the-audit-log}

Open **People** in **Settings** and choose **Read the audit log**. Each entry shows who did
what, when, and the value before and after. An entry about a block links to the block while it
exists.

- **It cannot be changed.** The database rejects every update and deletion. Only the
  scheduled removal of old entries is allowed, and the deletion of the
  [whole workspace](/server/workspaces#deleting-a-workspace).
- **Tampering shows.** Each entry contains a hash of the one before it. Anyone who may
  read the log can verify it with `GET /:workspace/audit-log/verify`.
- **A restart loses no entry** about an edit made in Bowrain, a member, a role or a review
  decision. The entry is saved together with the change itself.
- **It can be sent on** to your own security system (SIEM).

Content can be set back to an earlier value. That is a new edit, so the log keeps both.

<details>
<summary>For whoever runs the server</summary>

If a change is saved and its entry is missing a minute later, the server adds the entry. An
instance administrator can read what is missing at `GET /api/admin/audit/gaps`: entries not
yet added, changes without an entry, and logs that fail to verify.

</details>

## AI providers {#bring-your-own-ai-keys}

Bowrain sends a block to an AI provider only for an operation that uses AI, such as a draft,
a quality check or a context scan. The voice and the terms that apply go with it. With your
own key, drafting, checks, and finding and proposing terms run on your own account with that
provider and
[use no Bowrain credits](/server/billing-and-credits#bring-your-own-ai-key). If that provider
rejects the work, Bowrain does not send the text to its own provider. Bowrain still counts
the amount, to protect against abuse. A
[context scan](/server/context-scan#credits-and-quota) that somebody starts uses Bowrain's
provider.

## Usage data {#analytics}

Bowrain sends usage data about you only after you say yes. It asks once after you sign in,
and once more at a later sign-in if you don't answer. Until you say yes, and after a no,
nothing about your use goes to PostHog, and your browser stores no identifier for it.

Your answer belongs to your account. It counts in every browser, in the desktop app and on
the server, and also for what you do in the phone app, with `kapi` or through an AI
assistant. Change it in **User Settings**, under **Usage data**. After a no, Bowrain stops
sending at once and removes what it stored in your browser. Another browser or the desktop
app that is open at that moment follows when you load a page or start the app again.

After a yes, Bowrain sends usage data to PostHog. On bowrain.cloud, the web app and the
desktop app send it to `relay.bowrain.cloud`, an address of ours that passes it on to PostHog
in the EU. The server sends its events to PostHog in the EU directly. This is all that is sent:

| Sent | Never sent |
| --- | --- |
| Which kind of page you open, and what kind of button you click | Your name and your email address |
| Events such as a new project, a run, a review decision, a change of plan | The name and the address of a workspace or a project |
| An id of your account, of the workspace, of the project and of a block | Your content, and file names and paths |
| Languages, outcomes and counts | What you search for, or the text of what you click |
| Your type of browser or app, the size of its window, your time zone and how fast pages load | A recording of the screen |
| A mark, if the administrators of the server marked your account as an internal or a test account | |

As with every web request, your IP address reaches PostHog. For bowrain.cloud, PostHog is set
to discard it and stores none with a new event.

The desktop app records no clicks. It also sends nothing on a computer with Do Not Track set.

Two things don't depend on your answer. The server counts events that belong to a workspace
and to no person, such as a payment that Stripe reports. Error reports go to Sentry, without
your name, your email address or your content.

A server without an analytics key sends no usage data and doesn't ask.

The website bowrain.cloud and this documentation have no script that counts visits, and store only
what you choose there, such as light or dark. The [privacy policy](https://bowrain.cloud/privacy#usage) describes
what we count from the requests to our servers.

## Take your content out {#your-content-ownership-and-export}

Your files stay where they are. In a [connected repository or folder](/connect),
translations are written beside the originals, in the same format. The rest exports to open
formats:

| What | How | Format |
| --- | --- | --- |
| Content memory | `kapi memory export` | TMX 1.4 |
| Terms | `kapi terms export` | TBX, CSV or JSON |

## Change your email address {#change-your-email-address}

You sign in with this address, and Bowrain sends its emails to it.

1. In the web app, open **User Settings**. Beside your email address, select **Change**.
2. **Enter the new address**, and sign in once more.
3. **Enter the code** that the new address got, within 15 minutes. On a server with Keycloak,
   open the link in the email instead, within 24 hours.

Your old address works until then. Afterwards it gets an email about the change, and you are
signed out everywhere else. A server without **Change** on that page doesn't have
[the setting](/server/configuration#authentication) for it.

## Delete your account {#delete-your-account}

In the web app, open your account page and select **Delete…** at its end. In the phone app,
open **Settings** and select **Delete account**, which opens the same page.

1. **Hand over or delete** each workspace that has other members and no other owner. The page
   lists them, with a link to [hand over](/server/members-and-roles#hand-over) and one to
   [delete](/server/workspaces#deleting-a-workspace).
2. **Read what goes**, and type your email address.
3. **Sign in once more.** Your account is deleted.

Nobody can undo this. An API token cannot do it.

| What | What happens |
| --- | --- |
| Your name, email address, settings and notifications | Deleted |
| When you accepted the terms of service, and which version | Deleted |
| Your sign-in | Deleted. You are signed out everywhere |
| Your [API tokens](/server/permissions#api-tokens) | Deleted. A workflow or another program that uses one stops, also in a workspace that stays |
| A workspace with nobody else in it | Deleted with everything in it. Its subscription ends the same day, and the rest of the month is not paid back |
| A workspace with another owner, or where you are a member | It stays, without you |
| Your translations, reviews, terms and other decisions | They stay, by "Former member" |
| Your entries in the [audit log](#the-audit-log) | They stay, by "Former member", without IP address and browser |
| Open invitations, by you or to your email address | They end. Somebody else can invite the person again |
| Invoices | Stripe keeps them, as the rules for bookkeeping require |

The rest of your data goes within a day. You can create a new account with the same email
address later. It starts empty.

<details>
<summary>What is stored for a while</summary>

- The database keeps an entry of the audit log as it was written, so that the log can still be
  verified. An older entry can contain a name, an email address or an IP address. Bowrain
  shows none of them for a deleted account, and they go when the entry is removed.
- On Bowrain Cloud, backups are kept for 35 days and server logs for 30 days.
- If you said yes to [usage data](#analytics), the events stay at PostHog, with the id of an
  account that no longer exists.
- On your own server, Bowrain deletes the sign-in only if it has an
  [admin client](/server/configuration) of the identity provider. Without one, the page shows
  that the sign-in stays, with a link to it.
- If your sign-in cannot be deleted at that moment, the page shows it, and you can try again.
  If you do not, Bowrain deletes the account a day later. The sign-in can then still be at the
  identity provider, without an account.

</details>

If you cannot sign in any more, or want to have something else deleted, write to
**hello@bowrain.cloud**.

## Certifications and questions {#compliance-and-questions}

Bowrain does not currently have third-party certifications such as SOC 2 or ISO 27001. For
questions about security, compliance or data processing, including the current controls of
Bowrain Cloud, write to **hello@bowrain.cloud**.

## Related {#related}

- [Members and roles](/server/members-and-roles) and [Permissions](/server/permissions)
- [Run Bowrain yourself](/server/self-hosting)
