# Privacy policy

Version of {{version}}

This page describes which personal data Bowrain stores, why, for how long, and who else gets it. It
covers the website bowrain.cloud, the web app, the desktop app and the phone app, and
[kapi](#kapi).

{{company}} is responsible for the data on this page (the "controller" in the GDPR). Write to
[{{email}}](mailto:{{email}}) about anything here.

| | |
| --- | --- |
| Company | {{company}}, organisation number {{organisation_number}} |
| Address | {{address}} |
| Email | [{{email}}](mailto:{{email}}) |

A server that somebody else runs with the Bowrain software has its own privacy policy. This one does
not apply to it.

## The content of a workspace {#content}

A workspace contains texts, translations, terms and decisions, and they can mention people. The
customer who has the workspace is the controller of that data, and we process it for them under the
[data processing agreement](/terms#data-processing). If you are mentioned in such a text, write to the
customer. If you write to us, we send your message on to them.

The rest of this page is about the data that we are responsible for ourselves.

## What we store, why, and for how long {#what}

| Data | Why, and the legal basis | How long |
| --- | --- | --- |
| **Your account**: email address, name, language of your browser when you first signed in, settings, password if you have one, passkeys | To give you Bowrain. Agreement with you, or our legitimate interest when your employer or customer invited you (GDPR article 6(1)(b) and (f)) | Until you delete the account |
| **The terms you accepted**: the version and the time | To show that we have an agreement. Agreement, and legitimate interest | Until you delete the account |
| **Your work**: your roles, translations, reviews, comments and decisions, with the time | So that the people in a workspace can work together and see who decided what. Agreement, and legitimate interest | Until the workspace is deleted. When you delete your account, your work stays by "Former member" |
| **The audit log**: what you changed in a workspace, with time, IP address and type of browser | To show who did what, and to find misuse. Legitimate interest | Until the workspace is deleted. When you delete your account, Bowrain no longer shows the IP address and the browser |
| **Sign-in**: codes of your sessions, stored so that nobody can read them back | To keep you signed in, and to protect your account. Agreement | 30 days after the last use |
| **Your GitHub account**, if you link it: name and number of the account | To see that a label on a pull request is yours. Agreement | Until you unlink it or delete the account |
| **An invitation**: the email address of the person who is invited | To send the invitation. Legitimate interest of the person who invites and of us | Until it is used, revoked or expired, and the record of it until the workspace is deleted |
| **Payments**: plan, invoices, country and VAT number | To give you what you paid for (agreement), and for our bookkeeping (legal obligation, article 6(1)(c)) | Five years after the end of the year, as the Norwegian Bookkeeping Act requires |
| **The card that starts a trial**: a code made from the card, and the workspace. Nobody can read the number of the card from the code | To give the credits of a trial once for a card. Legitimate interest in preventing misuse | One year after the trial started, also when you delete your account |
| **Server logs**: requests, IP addresses and errors | To run the service, and to find faults and attacks. Legitimate interest | 30 days |
| **Visits to this website and its documentation**: the time, the page, the website you came from and the type of browser. No IP address | To see which pages people read. Legitimate interest | 13 months |
| **Error reports** | To correct faults. Legitimate interest | Up to 90 days |
| **Usage data**, only after you say yes | To improve Bowrain. Your consent, article 6(1)(a) | Up to seven years, also when you delete your account. It then has the number of an account that no longer exists |
| **What you write to us** | To answer you. Legitimate interest | Until the matter is closed, and up to two years after that |

Backups of the database are deleted after 35 days, so deleted data can be there for that long.

You do not have to give us any of this. Without an email address you cannot have an account, and
without the data for a payment you cannot subscribe. The number of your card goes from your browser
to Stripe and never to us.

We get the data from you. If somebody invites you, we get your email address from them. If you link
your GitHub account, we get its name and number from GitHub. If you pay, we get the status, the
country and the VAT number from Stripe.

### What we do not do {#what-not}

- We do not sell your data, and do not give it to anybody for advertising.
- We do not train AI models with your data or your content.
- We do not record your screen.
- We do not make decisions about you by automated means that have legal or similar effects.

## Emails {#emails}

We send emails that belong to the service, such as an invitation, a task, a change to approve, a
failed payment or a trial that ends. You choose in **User Settings** which notifications you want. We
send no newsletters.

## Usage data {#usage}

Bowrain asks you once after you sign in whether it can send usage data, and once more at a later
sign-in if you do not answer. **Until you say yes, and after a no, nothing about your use goes to our
analytics service.** You can change your answer at any time in **User Settings**, under **Usage
data**. It applies in every browser and app.

After a yes, we get the kind of page that you open, the kind of button that you select, events such as
a new project or a review, the numbers of your account, workspace and project, languages and counts,
the type and size of your browser window with your time zone, and how fast pages load. We never get
your name, your email address, your content, the names of files and projects, or what you search for.
The page [Security and privacy](https://bowrain.cloud/docs/server/security-and-privacy#analytics) has
the complete list.

Two things do not depend on your answer. The server counts events that belong to a workspace and to
no person, such as a payment. Error reports have no name, no email address and no content in them.

**On this website and in its documentation** no script counts visits or follows what you do. We count
the requests that our servers get when a page opens, with the time, the page, the website you came
from and the type of browser. Your IP address is not in that list, so we cannot recognise you on
another day. The website of kapi, neokapi.github.io, is at GitHub. We do not count visits there. GitHub
[stores the IP addresses of visitors](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages#data-collection)
for security.

## AI {#ai}

When somebody in a workspace uses AI, or a run drafts translations, Bowrain sends the text, the text
around it, and the terms and the voice that apply to our AI provider. It does not send your name or
your email address with it. If a text mentions a person, that is a part of what is sent.

The provider does not use it to train its models. It can store it for up to 30 days to find misuse.
If a workspace has its own AI key, most of this work goes to the provider of that key instead. The
page [Billing and credits](https://bowrain.cloud/docs/server/billing-and-credits#bring-your-own-ai-key)
shows which.

## Cookies and storage in your browser {#cookies}

The website stores nothing, except what you choose there, such as light or dark. The app stores only what it needs to
work, and what you chose:

| Name | What it does | How long |
| --- | --- | --- |
| `bowrain_session` | Keeps you signed in | 15 minutes, renewed while you use the app |
| `bowrain_refresh` | Renews the sign-in | 30 days |
| `bowrain_signed_in` | Shows the website that you are signed in, so that it can show **Go to app** | 15 minutes |
| `__Host-bowrain_signin` | Ties a sign-in that you started to this browser, so that nobody else can finish it | 10 minutes after the last code, or until you are signed in |
| `bowrain_return_path` | Takes you back to the page where you started to sign in | 10 minutes |
| `bowrain_intended_plan` | Remembers the plan that you selected before you signed in | 1 hour |
| `neokapi-theme`, `bowrain-mode` | Light or dark, after you chose one | 1 year, or until you delete it |
| `bowrain.ui-locale`, `visual-editor-reflocales-…`, `bowrain-open-in-desktop-dismissed` | The language of the app, the languages that you compare with, and a message that you closed | Until you delete them |
| `ph_…` | An identifier for usage data, only after you say yes | Until you say no, or one year |

If you sign in with a password, the page for it (auth.bowrain.cloud) sets cookies that keep the
sign-in safe. When you open a payment
form, Stripe sets cookies of its own to prevent fraud. See
[Stripe's page about cookies](https://stripe.com/legal/cookies-policy).

The one for usage data needs your consent, and is there only after you say yes. The law allows the
others without it, because the service needs them or you asked for them. That is why you see no cookie
banner.

## Who gets the data {#recipients}

People in your workspace see your name, your email address, your roles and your work.

We use these companies to run Bowrain. Each one can use the data only to do its work for us. The ones
with "Yes" in the last column can also process the [content of a workspace](#content), and are the
subprocessors in our data processing agreement.

| Company | What it does for us | Where | Content |
| --- | --- | --- | --- |
| Amazon Web Services | Servers, database, files, backups, sign-in, sending emails, delivery of the app and the website | Stockholm, Sweden. Pages and files reach you through servers near you, all over the world | Yes |
| OpenAI | AI, for example drafts and terms | Ireland, with processing in the United States | Yes |
| Sentry (Functional Software) | Error reports | Germany | No |
| PostHog | Usage data after a yes, and events that belong to a workspace and to no person | Germany | No |
| Expo (650 Industries) | Updates of the phone app. It gets the IP address, and the type and version of the phone and the app | United States | No |
| Microsoft (Microsoft 365) | The mailbox for what you write to us | See [below](#transfers) | No |

These companies are responsible themselves for what they do with the data:

| Company | When it gets data | Its privacy policy |
| --- | --- | --- |
| Stripe and Link | When you pay. We send your email address and the number of the workspace. You enter the rest in Stripe's form | [Stripe](https://stripe.com/privacy), [Link](https://link.com/privacy) |
| GitHub | When a workspace is connected to GitHub, and when you link your account | [GitHub](https://docs.github.com/site-policy/privacy-policies/github-general-privacy-statement) |
| Apple | When you install the phone app | [Apple](https://www.apple.com/legal/privacy/) |
| Your own AI provider, and other services that a workspace connects | When you use them | The policy of that service |

We also give data to an authority or a court when the law requires it, and to a company that takes
over Bowrain. We write to you before a takeover.

When we add or replace a company in the first table, we change this page, and write to the owner of each
workspace [30 days before](/terms#dpa-subprocessors) if it gets content.

## Transfers outside the EEA {#transfers}

We store the data in the EU. Some of the companies above belong to groups in the United States or
work there, so data can go to that country. It does so only in one of these ways:

- The company takes part in the EU-US Data Privacy Framework. The European Commission has decided that
  the data is protected well enough there (Decision (EU) 2023/1795).
- We or our supplier have an agreement with the European Commission's standard contractual clauses
  (Decision (EU) 2021/914).

Write to us if you want to know which one applies to a company, or to have a copy.

## Your rights {#rights}

Wherever you live, you can:

- **see** your data and get a copy of it,
- **correct** it, for the most part yourself in **User Settings**,
- **delete** it. You can [delete your account yourself](https://bowrain.cloud/docs/server/security-and-privacy#delete-your-account),
- **limit** how we use it, or **object** to a use that has our legitimate interest as its basis,
- **take it with you** in a format that a program can read,
- **withdraw your consent** to usage data at any time. What happened before stays lawful.

Write to [{{email}}](mailto:{{email}}). It costs nothing, and we answer within one month. We can ask
you to show that the account is yours. If we cannot do what you ask, we tell you why. Nobody is
treated worse for using a right.

You can also complain to the data protection authority. In Norway, that is Datatilsynet,
[datatilsynet.no](https://www.datatilsynet.no/). In another country, you can use the
[authority there](https://www.edpb.europa.eu/about-edpb/about-edpb/members_en), or the
[Information Commissioner](https://ico.org.uk/) in the United Kingdom.

If you live in the United States: we do not sell personal data, do not share it for advertising
across websites, and use no sensitive data to learn something about you.

## Children {#children}

Bowrain is a tool for work, and not made for children. You must be at least 16 years old to have an
account. If you think that a younger child has one, write to us and we delete it.

## How we protect the data {#security}

Connections to Bowrain are encrypted, and so are the database, the files and the backups. Members see
only the workspaces that they are in. The people who operate Bowrain have a sign-in of their own. The
page [Security and privacy](https://bowrain.cloud/docs/server/security-and-privacy) describes more. If
something happens to your data that is a high risk for you, we write to you.

## kapi and Kapi Desktop {#kapi}

kapi and Kapi Desktop work on your own computer, without an account. Your files stay there, unless you
connect a service or a Bowrain workspace.

They send usage data only after you say yes to a question. We then get the commands, options, formats
and screens that you use, the version and the operating system, and where you click on some screens.
We never get texts, file names or project names. There is a random identifier for each
computer, and no IP address is stored. The page
[Telemetry](https://neokapi.github.io/reference/telemetry) lists every event and shows how to
change your answer.

## Changes of this page {#changes}

When we change this page, we also change the date at the top. If a change is important for you, we write to
you before it applies. The
[history of this page](https://github.com/neokapi/neokapi/commits/main/bowrain/web/landing/legal/privacy.md)
is public.
