---
title: workspace
sidebar_position: 11
---

# kapi workspace

List the workspaces you can access on a Bowrain server, or create a new team
workspace. Requires authentication (run [`kapi auth login`](/cli/commands/auth)
first).

## Usage {#usage}

```bash
kapi workspace list
kapi workspace create --name "<name>" [--slug <slug>]
```

The server is resolved from `--server`, then `KAPI_SERVER_URL` /
`server.url` in [`kapi-server.yaml`](/cli/commands/config), then your stored login,
falling back to the hosted service (`https://app.bowrain.cloud`).

## Subcommands {#subcommands}

### `list` {#list}

Lists every workspace your account can access, marking your personal workspace.

```bash
kapi workspace list

# Example output:
# alice (Alice) [personal]
# acme (Acme Corp)
```

Add `--json` for machine-readable output:

```bash
kapi workspace list --json
```

### `create` {#create}

Creates a new team workspace. The slug is derived from `--name` when `--slug`
is omitted.

```bash
kapi workspace create --name "Acme Corp"
# Workspace created: acme-corp (Acme Corp)

kapi workspace create --name "Acme Corp" --slug acme
# Workspace created: acme (Acme Corp)
```

## Flags {#flags}

| Flag       | Applies to | Description                                      |
| ---------- | ---------- | ------------------------------------------------ |
| `--server` | both       | Server URL (overrides config and stored login)   |
| `--name`   | `create`   | Workspace name (required)                        |
| `--slug`   | `create`   | URL-friendly slug (derived from `--name` if omitted) |

## Exit Codes {#exit-codes}

- `0`: success
- `1`: error (not authenticated, server unreachable, slug conflict, …)

## Related Commands {#related-commands}

- [`kapi auth`](/cli/commands/auth): authenticate before listing or creating workspaces
- [`kapi init`](/cli/commands/init): connects the checkout to the workspace you name with `--workspace` and `--server`
