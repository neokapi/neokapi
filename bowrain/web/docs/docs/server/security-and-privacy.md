---
title: Security and privacy
sidebar_position: 20
description: Where your content is stored, who can read it, what is recorded, what is sent to AI providers and analytics, and how to take your content out.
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
| Are you certified? | [Not at present](#compliance-and-questions) |

## Sign-in {#authentication}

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
what, when, and the value before and after. An entry about a text links to the text while it
exists.

- **It cannot be changed.** The database rejects every update and deletion. Only the
  scheduled removal of old entries is allowed.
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

Bowrain sends a text to an AI provider only for an operation that uses AI, such as a draft,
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
| An id of your account, of the workspace, of the project and of a text block | Your content, and file names and paths |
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

## Certifications and questions {#compliance-and-questions}

Bowrain does not currently have third-party certifications such as SOC 2 or ISO 27001. For
questions about security, compliance or data processing, including the current controls of
Bowrain Cloud, write to **hello@bowrain.cloud**.

## Related {#related}

- [Members and roles](/server/members-and-roles) and [Permissions](/server/permissions)
- [Run Bowrain yourself](/server/self-hosting)
