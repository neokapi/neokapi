---
sidebar_position: 13
title: "Block placement"
description: How a block entry of a context file assigns a block to channels, how the producers choose a voice and term rules, and how review recomputes the governing fingerprint.
architecture: ../../architecture/context/coordinates-and-governance.md
keywords: [block placement, kapictx, block entries, signals, governance, review, implementation note, neokapi]
---

# Block placement

Implements [Coordinates and governance](../../architecture/context/coordinates-and-governance.md).

A single strings file can supply both the desktop and the mobile application.
A tab label may have room for twelve characters on a phone. A shared button
must fit both layouts. The file path alone cannot distinguish those cases.

## From a block to its channels {#channels}

The [placement fixture](https://github.com/neokapi/neokapi/blob/main/core/project/blocks_test.go)
defines a desktop collection that reads `ui/strings.json`. The file's
context file, `ui/strings.json.kapictx.yaml`, places some of its blocks
([Context files](context-files.md)):

```yaml
max_chars: 80
blocks:
  - keys: ["tabs.*"]
    channel: app/mobile
    kind: tab
    max_chars: 12
  - keys: ["shared.*"]
    channel: app/mobile
  - keys: ["shared.*"]
    channel: app/desktop
```

| Key | Where the block appears | Effect |
| --- | --- | --- |
| `about.title` | Desktop | The file's own rules apply. |
| `tabs.home` | Mobile | Use the mobile voice and check the tab against the twelve-character limit. |
| `shared.ok` | Mobile and desktop | Check both placements. One translation has to fit both. |

[BlockRule.Matches](https://github.com/neokapi/neokapi/blob/main/core/constraint/constraint.go)
accepts any listed key glob and requires every listed signal. A signal is a
property recorded by the reader, such as `androidxml.product`. A missing
property fails its match. An entry can use signals alone. With neither
keys nor signals, it matches nothing, and the context file fails to load.

[BlockPlacements](https://github.com/neokapi/neokapi/blob/main/core/project/blocks.go)
groups the entries that set `channel:` or `coordinates:` by their point, a
qualified channel and the coordinates, in the order the file writes them. A
block that matches two entries for the same point has one placement there.
`BlockPlacement.At` puts the channel in `GovernancePoint.Channel` and the
coordinates in `GovernancePoint.BlockCoordinates`, a string, so a point stays
usable as a map key. Comments resolve through `comments.channel`. A point
that already names a placement has no further placements.

## Drafting and review {#drafting-and-review}

[PlacedAt](https://github.com/neokapi/neokapi/blob/main/core/profile/placed.go)
returns the governing context and a key for grouping blocks. With several
placements it retains the file's voice and point. It combines the strictest
placement limits with the term rules of the file and every matched placement.
It also carries the profiles whose protected spans must survive translation.
The [check](https://github.com/neokapi/neokapi/blob/main/host/check_points.go)
evaluates each placement and reports conflicting voices as
`voice.points-conflict`.

The [resolver](https://github.com/neokapi/neokapi/blob/main/core/governing/resolver.go)
builds placements from the governance document for a target language.
A hosted server can therefore recompute the stamp for each block from the
same inputs as the checkout. The [resolver tests](https://github.com/neokapi/neokapi/blob/main/core/governing/resolver_test.go)
cover both a placed block and a document without placements.

The [commit check](https://github.com/neokapi/neokapi/blob/main/host/commitcheck.go)
records a single fingerprint directly. When an edit covers several governing
contexts, it sorts the distinct fingerprints and combines them with
`OverlayConfigFingerprint`. The [staleness check](https://github.com/neokapi/neokapi/blob/main/host/verify_staleness.go)
resolves each block again. A change to the mobile rules can therefore make a
shared button stale while leaving a desktop-only label current.
