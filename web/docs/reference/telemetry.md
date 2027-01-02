---
sidebar_position: 8
title: Telemetry
description: The usage data that kapi and Kapi Desktop send after you say yes, with every event and property, what is never sent, and how to change your answer.
keywords: [telemetry, privacy, analytics, consent, usage data, DO_NOT_TRACK, KAPI_TELEMETRY]
---

# Telemetry

The kapi command line and Kapi Desktop send usage data only after you say yes.
You get one question, and your answer counts for both programs. Before you
answer, kapi stores no usage data and sends nothing. It stores only how often it
has shown the question.

The usage data shows which commands, options, formats, screens, flows and agent
tools are in use. We use it to improve what people use and to remove what nobody
needs.

Versions up to 1.5.1 have no such question. Their command line sends nothing,
and their Kapi Desktop sends page views and runs only while you have turned on
**Usage statistics** in its settings.

## The question {#the-question}

You get the question in one of two places, whichever you use first:

- **Kapi Desktop** shows it in a dialog when the app starts.
- **The command line** prints it after a command has succeeded, when you work
  in a terminal. Enter counts as no.

A no is final: neither program shows the question again. If you close the dialog
or leave the question in the terminal without an answer, you get it once more at
a later start, and then no more. The terminal waits 30 seconds for an answer.
After that, or when you press Ctrl-C, the command ends as it does without the
question, and kapi prints how to answer later.

The question also covers where you [click](#clicks) on three of the screens of
Kapi Desktop.

The command line does not show the question when its input or output is not a
terminal, when an assistant runs it, in a CI environment, in `kapi mcp`, with
JSON or YAML output, with `--quiet`, or for help and shell completion. The kapi
container image never shows it and never sends usage data.

## Change your answer {#turning-it-off}

| To | Do this |
| --- | --- |
| Withdraw your yes | `kapi telemetry off`, or turn off **Usage data** in the settings of Kapi Desktop |
| Give a yes | `kapi telemetry on`, or turn on **Usage data** in the settings of Kapi Desktop |
| Look up your answer | `kapi telemetry status` |

Either way changes the answer for both programs. A no also deletes the random
identifier and every event that has not been sent.

Nothing is sent, whatever your answer is, when one of these is true:

| Condition | Scope |
| --- | --- |
| `KAPI_TELEMETRY=0` (or `false`) | The programs that you start with this environment variable |
| `DO_NOT_TRACK=1` (any value other than `0`) | The same, for every tool that follows this convention |
| `CI` is set | Every CI environment that sets it |
| `/etc/kapi/kapi.yaml` contains [a no](#whole-computer) | Everybody who uses the computer |
| The build has no telemetry key | A kapi that you compile yourself, unless you build it with a key |
| The build has the tag `notelemetry` | The client is not in the program |

An environment variable can turn usage data off, never on. With any other value
of `KAPI_TELEMETRY`, such as `1`, your answer counts.

`kapi telemetry status` prints the state and the reason in one line.

### Turn it off for a whole computer {#whole-computer}

As an administrator, you turn usage data off for everybody on a computer with macOS or
Linux with this file:

```yaml title="/etc/kapi/kapi.yaml"
telemetry:
  consent: no
```

It counts also for a person who has said yes, and nobody gets the question. A yes in
this file has no effect, because only each person can give one. kapi does not read the
file when `KAPI_CONFIG_DIR` is set. On Windows, set `KAPI_TELEMETRY=0` as a system
environment variable.

## Every event {#events}

The command line has these events:

| Event | When | Properties |
| --- | --- | --- |
| `cli_command_run` | A command ends | `command`, `options`, `formats_read`, `formats_written`, `duration_bucket`, `exit_class` |
| `mcp_tool_used` | A `kapi mcp` session ends, once for each tool that was called | `tool`, `calls` |

Kapi Desktop has these events:

| Event | When | Properties |
| --- | --- | --- |
| `app_opened` | The app starts | |
| `$pageview` | You open another page | `route` |
| `flow_run_started` | A flow or an update starts | `flow` |
| `flow_run_completed` | A flow or an update ends | `flow`, `outcome`, `duration_bucket` |
| `formats_used` | You open another page, a flow starts or ends, or the app closes, after the app has read or written files | `formats_read`, `formats_written` |
| `app_action_used` | The app closes, or once a day while it stays open, once for each action that you used | `action`, `calls` |
| `$$heatmap` | You open another page, a flow starts or ends, or the app closes, after you have clicked on one of [three screens](#clicks) | `$heatmap_data`, `$viewport_width`, `$viewport_height` |

There are no others. A test compares these tables with the code.

## Every property {#properties}

The value of a property is a number, or comes from a list in the program. Any
other value is replaced by the word in the last column, or left out.

| Property | Values | Any other value |
| --- | --- | --- |
| `command` | The name of a kapi command, such as `check` or `memory.import`, of a command of a plugin that we publish, or `root` for kapi without a command | `other`, or `plugin` for a command of another plugin |
| `options` | The names of the kapi options that you set, such as `target-lang`, without their values. A plugin's command has none | `other` |
| `formats_read` | The built-in formats that were read, such as `openxml` | `plugin` |
| `formats_written` | The built-in formats that were written | `plugin` |
| `tool` | The name of a kapi MCP tool, such as `check_file`, or of a tool of a plugin that we publish | `other`, or `plugin` for a tool of another plugin |
| `action` | A fixed name for something that you did in the app, such as `approve`, `run_checks` or `export_flow` | left out |
| `calls` | How often the tool was called in the session, or how often you used the action | left out |
| `$heatmap_data` | The fixed address of one of [three screens](#clicks), with the position of each click on it | left out |
| `$viewport_width` | The width of the window in pixels, as a multiple of 16 | left out |
| `$viewport_height` | The height of the window in pixels, as a multiple of 16 | left out |
| `route` | A fixed name for the page, such as `home` or `projects/checks` | `other` |
| `flow` | The name of a built-in flow, or `up` for an update of the project | `own`, for a flow that your project defines |
| `outcome` | `completed`, `failed` or `canceled` | left out |
| `duration_bucket` | `<100ms`, `<1s`, `<10s`, `<60s` or `>=60s`, and `unknown` in the app | left out |
| `exit_class` | `ok`, `error` or `usage` | left out |
| `app_version` | The version of the program | |
| `os` | The operating system, such as `darwin` | |
| `arch` | The processor architecture, such as `arm64` | |
| `surface` | `cli` or `kapi-desktop` | |
| `$lib` | `neokapi-host-telemetry`, the part of kapi that sends the event | |
| `$ip` | `0.0.0.0`, in place of your network address | |
| `$geoip_disable` | `true`, which turns off the lookup of a place for an address | |

The names of commands, options, formats, flows and tools are in
[names.json](https://github.com/neokapi/neokapi/blob/main/host/telemetry/names.json).
The names of the pages are in
[routes.json](https://github.com/neokapi/neokapi/blob/main/host/telemetry/routes.json),
and the names of the actions are in
[actions.json](https://github.com/neokapi/neokapi/blob/main/host/telemetry/actions.json).

Each event also has the time and an id of its own.

## Clicks {#clicks}

Kapi Desktop reports where you click on three of its screens. We use the
positions to find which parts of these screens people use. Each screen has a
fixed address. It is the same for every project and every document, and it opens
nothing:

| Screen | Address |
| --- | --- |
| Home, with all projects | `https://kapi-desktop.invalid/home` |
| The Home of a project | `https://kapi-desktop.invalid/project` |
| A document | `https://kapi-desktop.invalid/document` |

A click has these values:

| Value | Meaning |
| --- | --- |
| `x`, `y` | The position in the window, in pixels, as a multiple of 16 |
| `type` | `click` |
| `target_fixed` | `true`, because the position is the one in the window, also after you have scrolled |

A click has no text, no button and no name of a file or a project. The position
does not show which part of a document you clicked on, because the window can show
any part of it there.

The app reports the main mouse button only, and nothing while a dialog is open.
Until the event, the clicks are only in the memory of the app. A no deletes them.

## The identifier {#identifier}

Each event has a random identifier, a UUID. kapi makes it with the first event
after your yes and stores it under `telemetry.machine_id` in its configuration
file (`kapi config path` prints the location). The command line and Kapi Desktop
use the same one. It contains nothing about you or your computer. It connects the
events of one installation, so that we can count how many installations use a
feature.

## What is never sent {#what-is-never-collected}

- your texts and the content of your files,
- file names and paths,
- the names of your projects, and of your own flows, formats and checks,
- the arguments of a command and the values of its options,
- your username, the name of your computer, or your sign-in.

Help, shell completion and the `kapi telemetry` commands are not reported.

## Who receives the data {#who-receives-it}

We receive it, through PostHog, a service for usage data. The events go to an
address of ours, and from there to PostHog in the European Union, which stores
them for us. `kapi telemetry status` prints the address.

As with every request on the internet, the address receives it from your network
address. The events have `0.0.0.0` in its place.

## This website {#this-website}

This website has no script that counts visits and sets no cookies. Your browser
stores what you choose here, such as light or dark. GitHub hosts the site and
[stores the IP addresses of visitors](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages#data-collection)
for security.

## Delivery {#delivery}

Each event is written to a file under `~/.cache/kapi/telemetry`
(`$XDG_CACHE_HOME/kapi/telemetry` when that is set). A later command, or Kapi
Desktop while it runs, sends the waiting events in the background and deletes the
ones that arrived.

No command waits for the network. An event that was not sent stays in the
folder for a later command. The folder contains at most 500 events and nothing
older than 7 days. Past either bound, the oldest events are deleted.

`kapi telemetry off` and the switch in Kapi Desktop delete the folder at once.
With `KAPI_TELEMETRY=0` or `DO_NOT_TRACK=1`, the next command deletes it. A
build with a telemetry key also deletes it when `CI` is set, or when there is no
yes.
