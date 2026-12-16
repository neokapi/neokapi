---
title: init
sidebar_position: 1
---

# kapi init

Prepare a checkout for work on content. Choose a local project, a new
workspace project or a connection to one your team already uses.

## Usage {#usage}

```bash
kapi init [flags]
```

## Local setup {#interactive-mode}

Run `kapi init` in the project root. It inspects the files and proposes
collections without asking questions. It works offline. A stored login
alone leaves the project local.

For example, to work on English help pages and prepare French and German
editions, run this in the directory that contains the pages.

```bash
kapi init --name Help --source-locale en --target-locale fr --target-locale de
```

## Examples {#examples}

To have reviewers work on those pages in Bowrain, install the
[kapi connector](/server/connectors/kapi) and sign in. Use your server's
address in place of the hosted address if you run Bowrain yourself.

```bash
kapi auth login --server https://app.bowrain.cloud
```

Choose **one** of the following commands in the project root. Substitute
your workspace slug for `acme`.

**Create a project in the workspace** to share the checkout's work.

```bash
kapi init --server https://app.bowrain.cloud --workspace acme
```

**Join an existing project** to use the same context as its reviewers.
Replace `abc123` with the project ID.

```bash
kapi init --server https://app.bowrain.cloud --workspace acme --project abc123
```

**Start without an account** if you want to claim a server project later.
Keep the printed claim link private. To share context, sign in to that
server and [claim the project](/cli/commands/auth#auth-claim).

```bash
kapi init --server https://app.bowrain.cloud --anonymous
```

## What happens {#what-happens}

1. In a new project, kapi writes `kapi.yaml` with a stable ID and collections
   based on the files it finds. It respects `.gitignore`. A preset can
   supply a layout before files exist.
2. In an existing project, it keeps your collections and suggests additions
   for uncovered files. Edit the recipe to change existing language settings.
3. By default it writes [agent guidance](#version-control).
4. With `--server`, the Bowrain plugin connects the project. It records
   the required plugin and project URL in the recipe. A workspace project
   supplies its context identity and log. If the connection fails after
   local setup, fix the reported problem and run the command again.

Running the command on a connected checkout keeps its connection. It
doesn't switch the checkout to a different project.

## Options {#options}

| Option | Effect |
| --- | --- |
| `--dir` | Work in this directory instead of the current one. |
| `--name` | Set the display name. Defaults to the directory name. |
| `--source-locale` | Set the source language. Defaults to `en`. |
| `--target-locale` | Add a target language. Repeat for each language. Omit for source-only work. |
| `--list-presets` | List available presets and exit. |
| `--preset`, `--framework` | Use a known catalog layout. |
| `--mint-id` | Give an existing recipe a stable ID if it lacks one. |
| `--agents` | Select the coding agents to configure, `all` or `none`. |
| `--no-rules-files` | Skip writing rules and their references in `AGENTS.md` and `CLAUDE.md`. |

The Bowrain plugin supplies the following options. Include `--server` to
activate the connection.

| Option | Effect |
| --- | --- |
| `--server` | Supply the base URL of the Bowrain server. |
| `--workspace` | Choose a workspace by slug. Specify it when you belong to several. |
| `--project` | Link an existing server project by ID. |
| `--anonymous` | Create a server project with a claim link. |
| `--email` | With `--anonymous`, request a claim link by email. |

## JSON output {#json-output}

Although `--json` is a global option, setup prints progress as text.
Use the exit status to detect a failure and read the resulting `kapi.yaml`
for the connection. Avoid logging a claim link.

## Recipe file {#recipe-file}

For a connected project, look for these entries alongside your generated
`id`, `defaults` and `collections`. The URL identifies the server, workspace
and project.

```yaml
requires:
  bowrain: "*"
server:
  url: https://app.bowrain.cloud/acme/abc123
```

The [project model](/cli/project-model) describes the other fields.

## Server URL resolution {#server-url-resolution}

Pass the same base URL to [login](/cli/commands/auth#auth-login) and
`init --server`. Login can use a default address. The explicit `--server`
on init requests a connection. Once connected, the project records its
own URL under `server.url`.

## Project discovery {#project-discovery}

Start setup at the intended root. Project commands such as `kapi status`
search upward from a subdirectory for `kapi.yaml`.

## Version control {#version-control}

Review and commit the recipe, including its ID. Keep the agent setup your
project uses, including `.kapi/rules.md`, the references in `AGENTS.md`
and `CLAUDE.md`, any folder-specific rules, the MCP configuration and the
kapi skill. The default setup includes Claude Code and detects other
supported hosts by their directories.

`kapi state path` locates this checkout's state outside the repository.
Keep credentials, claim links and local state private.

## Next steps {#next-steps}

Check that the collections cover the intended files and the languages
match the project. [Send the source](/cli/commands/push) when it is ready
for review. [Pull the results](/cli/commands/pull) to inspect the changes
in your checkout.
