---
title: Connectors
sidebar_position: 12
---

# Connector System

Architecture: [Connectors](/developer/architecture/connectors).

Connectors read content from external systems into the content store. A connector to a repository also takes the translated files. The sections below cover the Go interfaces. To configure connectors on a server, see [Connectors](/server/connectors).

## Connector Interfaces {#connector-interfaces}

Choose the interface by who initiates the exchange.

| Owner | Source | Contract |
| --- | --- | --- |
| Framework | [`core/venue/connector/connector.go`](https://github.com/neokapi/neokapi/blob/main/core/venue/connector/connector.go) | `ConnectorBase` covers identity, configuration, status and lifetime. |
| Checkout | [`core/venue/connector/source.go`](https://github.com/neokapi/neokapi/blob/main/core/venue/connector/source.go) | `SourceConnector` embeds the base and adds `Push` and `Pull`. The implementation lives in `host/venue/source`. |
| Server | [`bowrain/core/connector/integration.go`](https://github.com/neokapi/neokapi/blob/main/bowrain/core/connector/integration.go) | `IntegrationConnector` embeds the same base and adds `List` and `Fetch` with Bowrain content items and options. A connector that takes files, such as the forge connector, also implements `Publisher`. |

A repository can use either route. A developer running kapi initiates a
push from the checkout. A forge webhook instead starts a fetch
from the repository, and Bowrain delivers the translations as a pull request.

## Categories {#categories}

Connectors are organized by category:

| Category    | Description                | Built-in                    |
| ----------- | -------------------------- | --------------------------- |
| `file`      | Local filesystem content   | FileConnector               |
| `code`      | Source code repositories   | GitConnector, ForgeConnector |
| `cms`       | Content management systems | WordPressConnector          |
| `design`    | Design tools               | FigmaConnector              |
| `marketing` | Marketing platforms        | HubSpotConnector            |

## Built-in Connectors {#built-in-connectors}

### FileConnector {#fileconnector}

Wraps the `FormatRegistry` to read/write content files. Single-tenant hosts only; see [Connector Registry](#connector-registry):

```go
config := map[string]string{
    "path":   "/path/to/content",
    "format": "json",  // Optional: auto-detected from extensions
}
```

`Fetch` returns a `RedactedSourceError`, and no content, when a `kapi.yaml` in the folder of a file or above it declares redaction (`project.CheckManifestRedaction`). The git and forge connectors read files through this one, so the check covers them. It runs before the files are read and again after, because another fetch can bring a newer commit into a shared checkout meanwhile.

### GitConnector {#gitconnector}

Clone/pull repositories and discover resource files via glob patterns:

```go
config := map[string]string{
    "repo":     "https://github.com/org/repo.git",
    "branch":   "main",
    "patterns": "src/locales/**/*.json",
}
```

The repository URL must use https, on any port. Before each clone, pull or push, the connector resolves the host and rejects a loopback, private or link-local address. git then connects only to the addresses that passed, and it follows no redirect.

### ForgeConnector {#forgeconnector}

Wraps the git connector for GitHub/GitLab repositories and adds branch-and-pull-request delivery: a push webhook triggers the server, and results come back as one pull/merge request that every delivery updates in place. See [GitHub / GitLab connector](/server/connectors/github) for configuration.

`Publish` takes a `DocumentTranslation` for each document and language, and returns a `PublishReport`:

1. The delivery branch is recreated from the tracked branch.
2. The file connector reads each `Source` again with a skeleton (`format.NewWiredSkeleton`). `core/reconcile` matches the blocks it reads to the durable keys, content hashes and context hashes in the request, so two equal blocks keep their own translations. The format's writer puts the rest of the file back byte for byte.
3. Where the branch has `Path` and not `Source`, and `NamesBlocksByKey` is true for the format, the entries of `Path` are updated by name with the translations marked `Current`.
4. Every other translation goes to `LeftOut` with a reason.
5. Changed files are committed and pushed, and the pull request is opened or updated. Without a change, nothing is pushed.

A format with no skeleton can't be delivered: its files are reported as `unreadable`. A `Path` that is a symbolic link, or lies below one, is not written and is reported as `link`.

### WordPressConnector {#wordpressconnector}

REST API integration for WordPress posts. Use a WordPress [application password](https://wordpress.org/documentation/article/application-passwords/), not the account login password (see the [WordPress connector guide](/server/connectors/wordpress)):

```go
config := map[string]string{
    "url":      "https://example.com",
    "username": "editor",
    "password": "xxxx xxxx xxxx xxxx xxxx xxxx", // application password
}
```

### FigmaConnector {#figmaconnector}

REST API for Figma text nodes with DisplayHints from bounding boxes:

```go
config := map[string]string{
    "token":    "figma-personal-access-token",
    "file_key": "abc123def456",
}
```

### HubSpotConnector {#hubspotconnector}

REST API for HubSpot CMS pages:

```go
config := map[string]string{
    "api_key": "hubspot-api-key",
}
```

## Connector Registry {#connector-registry}

The registry is in `bowrain/core/connector`; the concrete implementations and their registration helpers are in `bowrain/connector`.

Which types a registry offers is a security boundary, not a capability list, so there is no "register everything" helper; each host declares the surface it is:

| Helper             | Registers                                     | Used by                     |
| ------------------ | --------------------------------------------- | --------------------------- |
| `RegisterServer`   | forge, wordpress, figma, hubspot              | Bowrain server, ingest worker |
| `RegisterForgeApp` | the forge connector in GitHub App mode        | Bowrain server, when a GitHub App is configured |
| `RegisterLocal`    | file, git, forge, wordpress, figma, hubspot   | single-tenant hosts          |
| `RegisterRemote`   | wordpress, figma, hubspot                     | remote subset shared by the server and local registries |

A connector is built from a config map, and on a multi-tenant server that map is sent over the workspace connectors API by anyone holding `PermManageConnectors`. The `file` and `git` connectors take a filesystem path from that config, so `RegisterServer` omits them: a tenant must not be able to set a path on the host the server runs on. Server-side work that genuinely needs a local checkout (the context scan's repository harvest, for example) constructs its connector directly in Go with a path the server sets.

```go
reg := connector.NewRegistry()
bowrainconn.RegisterServer(reg, formatReg) // forge, wordpress, figma, hubspot

// Create a connector instance
c, err := reg.NewConnector("wordpress", config)

// List available types
types := reg.List()
```

Every remote connector's HTTP client is built from a `bowrain/safehttp` policy, because a base URL in a connector config is tenant input aimed at the network the server is on. The policy resolves and re-checks the host at connect time, disables environment proxies, re-applies itself to every redirect hop, and rejects loopback, private, link-local, CGNAT, multicast, and unspecified addresses. A new connector that dials a configured host must use it; `core/httputil` is about TLS and retries, and is not a substitute.

At the API level, connector instances are workspace-scoped: they are created with `POST /api/v1/{workspace}/connectors` and addressed under that workspace. See [Connectors](/server/connectors) for the setup guides.

## Implementing a Custom Connector {#implementing-a-custom-connector}

Implement `IntegrationConnector` from `bowrain/core/connector`. Register a
factory with the registry for the intended host. The category comes from
the shared `core/venue/connector` package. This registration function takes
your constructor as a parameter.

```go
package integration

import (
    platform "github.com/neokapi/neokapi/bowrain/core/connector"
    venue "github.com/neokapi/neokapi/core/venue/connector"
)

func RegisterHelpCenter(reg *platform.Registry, newHelpCenter platform.Factory) {
    reg.Register("help-center", venue.CategoryCMS, newHelpCenter)
}
```
