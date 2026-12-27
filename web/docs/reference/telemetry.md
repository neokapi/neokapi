---
sidebar_position: 8
title: Telemetry
description: What the kapi command line and Kapi Desktop send about their use, the exact event list and payload shape, the privacy invariants, and every way to turn it off.
keywords: [telemetry, privacy, analytics, opt out, DO_NOT_TRACK, KAPI_TELEMETRY, anonymous usage data]
---

# Telemetry

The released kapi command line sends no usage data. It has no reporting key,
and without a key kapi records nothing and sends nothing. The same is true of
a kapi that you compile yourself, unless you build it with a key.

Kapi Desktop is a separate program. See [Kapi Desktop](#kapi-desktop) for what
it sends and when.

All other sections describe a build of the command line that has a reporting
key. Such a build collects a small amount of anonymous usage telemetry (which
built-in commands are run, how long they take, in coarse buckets, and whether
they succeed) to guide development priorities. In a build with a key, telemetry
is **opt-out**: it is on by default, a notice on first use describes it, and
any of the switches below turns it off. `kapi telemetry status` prints whether
your build sends anything.

## What is collected {#what-is-collected}

The command line has two events. There are no others.

| Event | When | Properties |
| --- | --- | --- |
| `cli_first_run` | Once, at the moment the first-run notice is printed | common properties only |
| `cli_command_run` | After a top-level command completes | `command`, `duration_bucket`, `exit_class`, plus the common properties |

Common properties on every event: `app_version` (the kapi version),
`os` (e.g. `darwin`), `arch` (e.g. `arm64`), and `surface` (`cli`).

Property values are restricted to fixed vocabularies:

- **`command`**: the name of the command that ran, but only for kapi's
  built-in verbs (for subcommands, the dotted path, e.g. `memory.import`).
  A command contributed by a plugin is reported as the literal string
  `plugin`; a verb that matched nothing is reported as `other`; a bare
  `kapi` invocation is reported as `root`. Plugin and unknown verb names
  are never transmitted.
- **`duration_bucket`**: one of `<100ms`, `<1s`, `<10s`, `<60s`, `>=60s`.
  The exact duration is not reported.
- **`exit_class`**: `ok`, `error`, or `usage`.

Events are keyed by a single identifier: a random UUID generated on the
machine the first time telemetry is eligible to run, stored under the
`telemetry.machine_id` key in the app configuration file (`kapi.yaml` in the
user config directory (`~/.config/kapi` on Linux,
`~/Library/Application Support/kapi` on macOS). `kapi config path` prints the
resolved location. It encodes nothing (neither the hostname, the username, nor
any hardware identifier), and deleting it causes a new random one to be
generated.

`kapi telemetry status` prints the current state, the reason when disabled,
and this payload shape.

## What is never collected {#what-is-never-collected}

Under no circumstances do events contain:

- command **arguments** or **flag values**,
- **file paths**, **file contents**, or any extracted text,
- **project names** or `kapi.yaml` contents,
- hostnames, usernames, IP-derived geolocation beyond what any HTTP request
  reveals, or any other personal information.

Help and shell-completion invocations (`--help`, `kapi help`,
`kapi completion`, and the hidden completion machinery) emit nothing, and
the `kapi telemetry` command group itself is never reported.

## Turning it off {#turning-it-off}

Telemetry is disabled when **any** of the following is true; a single switch is
enough:

| Switch | Scope |
| --- | --- |
| `kapi telemetry off` | Persisted in the kapi configuration file; `kapi telemetry on` reverses it |
| `KAPI_TELEMETRY=0` (or `false`) | Environment, per invocation or exported |
| `DO_NOT_TRACK=1` (any non-empty value other than `0`) | The cross-tool console convention |
| `CI` set in the environment | Automatic; CI runs never report |
| Built with `-tags notelemetry` | Compile-time: the entire client is excluded from the binary |
| No reporting key in the build | Automatic; this includes the released kapi and any kapi you compile yourself without a key |

When telemetry is disabled, no events are sent, no first-run notice is shown,
and no identifier is generated.

## Delivery {#delivery}

Each event is written to a file under `~/.cache/kapi/telemetry`
(`$XDG_CACHE_HOME/kapi/telemetry` when that is set). The next command sends
the waiting events in the background to a European Union PostHog ingestion
endpoint and deletes the ones that arrived. An event therefore arrives with
the next command, not when its own command ends, and the events of the last
command before a long pause arrive when kapi next runs.

No command waits for the network at exit. Events that have not been sent
when a command ends stay in the folder for a later command, and a failed
request keeps them there. The folder contains at most 500 events and nothing
older than 7 days; past either bound the oldest events are deleted when kapi
records the next one.

When you turn telemetry off, the events that have not been sent are deleted.
`kapi telemetry off` deletes the folder at once and sends nothing from it.
With `KAPI_TELEMETRY=0` or `DO_NOT_TRACK=1`, the next command deletes it. This
is the same in every build. A build with a reporting key also deletes the
folder when `CI` is set.

A build that cannot send events, because it has no reporting key or was built
with `-tags notelemetry`, leaves the folder as it is unless you turned
telemetry off. It therefore does not delete events that another build on your
machine stored.

## The first-run notice {#the-first-run-notice}

The first time an eligible command runs in an enabled build, kapi prints a
short notice to stderr stating what is collected, what never is, the
opt-out switches, and a link to this page. It is printed exactly once and
recorded in the configuration file (`telemetry.notice_shown`). Ineligible
runs (help, completion, or any run with telemetry disabled) neither show
the notice nor consume it.

## Kapi Desktop {#kapi-desktop}

Kapi Desktop can send usage statistics to a European Union PostHog ingestion
endpoint. In the released app they are off when the app starts. The app sends
events only after you turn on **Usage statistics** in **App settings**, and
stops when you turn the switch off or quit the app. At the next start they are
off again. An app that you compile yourself has no reporting key, shows no
switch and sends nothing.

The app can send these events:

| Event | When | Properties |
| --- | --- | --- |
| `app_opened` | When the app starts with usage statistics on, which does not happen in the released app | common properties only |
| `$pageview` | When you open another page of the app | `route` |
| `flow_run_started` | When you start a flow or an update | `flow`, `file_count` |
| `flow_run_completed` | When a run ends | `flow`, `outcome`, `duration_bucket` |

- **`route`**: a fixed name for the page, such as `home` or
  `projects/review-queue`. It never contains a project name or a file path.
- **`flow`**: the name of the flow as your project defines it, or `up` when you
  bring a project up to date from its overview. If you name a flow after a
  customer or a product, the event contains that name.
- **`file_count`**: the number of files you selected for the run, when you
  selected files.
- **`outcome`**: `completed`, `failed`, or `canceled`.
- **`duration_bucket`**: one of `<1s`, `<10s`, `<60s`, `>=60s`, or `unknown`.

Every event also has `surface` (`kapi-desktop`), the random identifier from
`telemetry.machine_id`, and the properties that the PostHog library adds, such
as the browser engine and operating system with their versions, your language
and time zone, the size of the screen and the window, and random identifiers
for the session. The app removes the page title and every address from an
event. It records no clicks, no screen contents and no errors. The identifier
is created when the app first starts, also when usage statistics are off.

The first time the released app starts, it shows this notice, with the buttons
**Disable** and **OK**:

> Kapi collects anonymous usage statistics: screen views and feature usage,
> never your content, project names, or file paths. This helps prioritize
> improvements. You can turn it off now, or at any time in App settings.

Neither button starts sending: usage statistics stay off until you turn on the
switch in **App settings**.
