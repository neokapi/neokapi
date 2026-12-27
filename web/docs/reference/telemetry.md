---
sidebar_position: 8
title: Telemetry
description: The usage data that kapi and Kapi Desktop send after you say yes, with every event and property, what is never sent, and how to change your answer.
keywords: [telemetry, privacy, analytics, consent, usage data, DO_NOT_TRACK, KAPI_TELEMETRY]
---

# Telemetry

The kapi command line and Kapi Desktop send usage data only after you say yes.
You get one question, and your answer counts for both programs. Before a yes,
nothing is stored for sending, no identifier is made and nothing is sent.

The usage data shows which commands, screens, formats and tools are in use. We
use it to find what to improve and what to remove.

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
a later start, and then no more. The terminal waits one minute for an answer.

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
| The build has no telemetry key | A kapi that you compile yourself, unless you build it with a key |
| The build has the tag `notelemetry` | The client is not in the program |

`kapi telemetry status` prints the state and the reason in one line.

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
| `formats_used` | You open another page, or a flow starts or ends, after the app has read or written files | `formats_read`, `formats_written` |

There are no others. A test compares these tables with the code.

## Every property {#properties}

The value of a property comes from a list in the program. A value from outside
the list is replaced by the word in the last column, or left out.

| Property | Values | Any other value |
| --- | --- | --- |
| `command` | The name of a kapi command, such as `check` or `memory.import`, of a command of a plugin that we publish, or `root` for kapi without a command | `other`, or `plugin` for a command of another plugin |
| `options` | The names of the kapi options that you set, such as `target-lang`, without their values. A plugin's command has none | `other` |
| `formats_read` | The built-in formats that were read, such as `openxml` | `plugin` |
| `formats_written` | The built-in formats that were written | `plugin` |
| `tool` | The name of a kapi MCP tool, such as `check_file`, or of a tool of a plugin that we publish | `other`, or `plugin` for a tool of another plugin |
| `calls` | How often the tool was called in the session | left out |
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
[names.json](https://github.com/neokapi/neokapi/blob/main/host/telemetry/names.json),
and the names of the pages are in
[routes.json](https://github.com/neokapi/neokapi/blob/main/host/telemetry/routes.json).

Each event also has the time, an id of its own, and a random identifier. The
identifier is a random UUID. kapi makes it with the first event after your yes
and stores it under `telemetry.machine_id` in its configuration file (`kapi
config path` prints the location). It contains nothing about you or your
computer. It connects the events of one installation, so that we can count how
many installations use a feature.

## What is never sent {#what-is-never-collected}

- your texts and the content of your files,
- file names and paths,
- the names of your projects, and of your own flows, formats and checks,
- the arguments of a command and the values of its options,
- your username, the name of your computer, or your sign-in.

Help, shell completion and the `kapi telemetry` commands are not reported.

## Delivery {#delivery}

Each event is written to a file under `~/.cache/kapi/telemetry`
(`$XDG_CACHE_HOME/kapi/telemetry` when that is set). A later command, or Kapi
Desktop while it runs, sends the waiting events in the background to PostHog in
the European Union, and deletes the ones that arrived. As every server does, the
one at PostHog receives the request from your network address.

No command waits for the network. An event that was not sent stays in the
folder for a later command. The folder contains at most 500 events and nothing
older than 7 days. Past either bound, the oldest events are deleted.

`kapi telemetry off` and the switch in Kapi Desktop delete the folder at once.
With `KAPI_TELEMETRY=0` or `DO_NOT_TRACK=1`, the next command deletes it. A
build with a telemetry key also deletes it when `CI` is set, or when there is no
yes.
