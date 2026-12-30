# Documentation release channels

Both documentation sites ship on two channels. The stable channel describes the latest
GA release; the next channel describes `main`.

| Site | Stable | Next | Host |
|---|---|---|---|
| kapi docs (`web/`) | `https://neokapi.github.io/` | `https://neokapi.github.io/next/` | the `neokapi.github.io` org Pages repository |
| bowrain docs (`bowrain/web/docs/`) | `https://bowrain.cloud/docs/` | `https://bowrain.cloud/docs/next/` | one S3 origin behind CloudFront |

The stable channel is built from the **`docs/stable`** branch. A GA release moves
that branch to its tag; a person cherry-picks a docs fix onto it between
releases. The next channel is built from every push to `main` and carries a
banner naming the release in progress, so a reader knows which version the page
describes before following it.

Both sites use one stable branch because the products share release commits,
build dependencies and the project manifest. If their GA releases move to
separate commits, use separate branches (`docs/stable-kapi` and
`docs/stable-bowrain`).

The bowrain **landing** at `https://bowrain.cloud/` keeps deploying from `main`.
It is the product's front page rather than release documentation.

## What builds what

| Ref | Workflow | Channel | Where it lands |
|---|---|---|---|
| `main` | `docs-kapi.yml` | next | artifact `kapi-site-next` → `pages-deploy.yml` → `/next/` |
| `docs/stable` | `docs-kapi.yml` | stable | artifact `kapi-site` → `pages-deploy.yml` → the repository root |
| a pull request | `docs-kapi.yml` | next | artifact `kapi-site` → the preview slot `/web/prs/<N>/neokapi/docs/` |
| `main` | `deploy-landing.yml` | next | landing at `s3://$LANDING_BUCKET/`, docs at `…/docs/next/` |
| `docs/stable` | `deploy-landing.yml` | stable | docs at `s3://$LANDING_BUCKET/docs/` |

Each workflow resolves the channel from the ref it builds and takes a
`workflow_dispatch` input named `ref`. Dispatching from `main` with
`ref: docs/stable` checks out that branch and publishes production, so the
workflow definitions live on `main` alone and a `docs/stable` cut from an older
tag still deploys with the current steps. A push to `docs/stable` is different:
GitHub runs the copy of the workflow on that branch, so a change to a workflow
applies to such a push only after a release has moved the branch.

Two safeguards keep the channels apart:

- **kapi.** `pages-deploy.yml` routes by artifact name. `kapi-site` is slotted at
  the repository root and `kapi-site-next` under `/next/`, and the root clean
  keeps `next` along with `web` and `storybook`.
- **bowrain.** Each `aws s3 sync --delete` is scoped to its own prefix, so it
  prunes that prefix alone. The landing sync excludes `docs/*`, the stable docs
  sync excludes `next/*` and `next.html`, and the next docs sync targets
  `docs/next` outright. A page or an asset that leaves a site is deleted from
  the bucket by the next deploy of that channel.

`deploy-landing.yml` uploads before it deletes: first the scripts, styles and
pictures, then the pages, then it invalidates the CDN and waits until that has
completed. Only then does it delete the files that are no longer in the build.
A page is therefore whole at every moment of the deployment. When a step fails,
the job stops and deletes nothing more, so the site works, and the next
deployment deletes what is left over.

One deployment of a channel runs at a time. The concurrency group in
`docs-kapi.yml` and `deploy-landing.yml` comes from the channel that is built,
so a push to `docs/stable` and a dispatch with `ref: docs/stable` wait for each
other. The two channels write to different places and can run together. GitHub
keeps one waiting run per group: a newer one replaces it, and it builds the same
branch in its newer state.

The publish step for kapi, `pages-deploy.yml`, has one group for the stable
channel too. It takes the channel from the title of the run that built the site.

`pages-deploy.yml` follows the builds through the `workflow_run` event. GitHub
raises no such event for a run that `GITHUB_TOKEN` started, which is how a
release starts the stable build. A stable build that was dispatched therefore
starts `pages-deploy.yml` itself, with its own run id as the input `run`, and
`pages-deploy.yml` skips the event for such a run. So each stable build is
deployed once:

| The stable build was started by | What starts the deployment |
|---|---|
| a release, or a person with `gh workflow run docs-kapi.yml -f ref=docs/stable` | the last job of `docs-kapi.yml` |
| a push to `docs/stable` | the `workflow_run` event |

A dispatch of `pages-deploy.yml` accepts only a stable build that ran from the
default branch and still has its artifact. It stops with an error otherwise.

### The two channel-root files on the apex

The apex CloudFront router (`modules/apex-site` in `bowrain-infra`) appends
`.html` to clean URLs under `/docs/`, matching `trailingSlash: false`.
Explicit rules handle `/docs/` and `/docs/<locale>/`. The channel roots
`/docs/next/` and `/docs/next/qps/` instead resolve to `/docs/next.html` and
`/docs/next/qps.html`.

`deploy-landing.yml` creates these two files when assembling the site. Pages
below the channel roots use the normal `.html` mapping. This keeps channel
routing within the site deployment without changing the CloudFront function.

The same mapping applies to redirects. The Docusaurus redirect plugin writes the
redirect for `/docs/X` to `X/index.html`, where the router never looks, so the
assemble step copies it to `X.html`. An address that is neither a page nor a
redirect of the current build answers with the not-found page.

## Versions and download links

The banner and the switch name two versions: the one the channel describes and
the latest GA. CI resolves both from the published releases (`gh release list`,
family `v[0-9]*` for kapi and `bowrain-v[0-9]*` for bowrain) and passes them as
`DOCS_CHANNEL_VERSION` and `DOCS_STABLE_VERSION`, so the docs checkout stays
shallow. A local build with neither variable falls back to `git describe --tags`
in the site config, and a build that finds no version leaves the banner and the
switch off the page rather than naming a blank one.

The stable site's installation page is updated at build time:
`docs-kapi.yml` runs `scripts/update-website-downloads.sh <tag>` against the
release being deployed and commits nothing. The rolling auto-PR that
`release-docs.yml` opens still targets `main`, which keeps the next channel's
committed page current.

Updating production download links during the build keeps them tied to the
release being deployed, independently of the auto-PR's merge status.

The script refuses to update links when a platform has no release asset.
Windows assets become available after signing with
`scripts/publish-windows-signed.sh`. Until then, the page retains its existing
links and the step records a warning. Redeploy after signing to update them.

## A GA release moves the branch

`release-docs.yml`'s `stable-branch` job runs on a GA tag of either product
(`v1.2.0`, `bowrain-v1.2.0`) and does two things:

1. Moves `docs/stable` to the tag's commit with `scripts/move-docs-stable.py`,
   `contents: write` and `GITHUB_TOKEN`. The `docs/*` refs have no ruleset, so
   no deploy key is involved.
2. Dispatches `docs-kapi.yml` and `deploy-landing.yml` from the default branch
   with `ref: docs/stable`. `workflow_dispatch` is one of the two events
   `GITHUB_TOKEN` may raise that still start a run.

A push with `GITHUB_TOKEN` starts no workflow, so each site is deployed once.

A docs fix that a person put on the branch is a commit of its own there, so the
branch is often not an ancestor of the next tag. The script has three outcomes:

| The branch | What happens |
|---|---|
| is an ancestor of the tag | a plain push |
| has commits of its own, and the tag has every change they make | a push with `--force-with-lease` on the commit that was checked. The run's log lists the commits |
| has a change that the tag does not have | nothing moves. The job fails and lists the commits and their files, and no site is deployed |

A change counts as present when merging the branch into the tag alters nothing,
or when the file's history on `main` had the whole change and `main` edited the
file again later. A change that `main` took back counts as missing.

When the job stops, look at the listed commits. If the site still needs them,
move the branch to the tag and cherry-pick them again. If it does not, move the
branch without them. Then redeploy by hand:

```bash
git fetch origin --tags
old=$(git rev-parse origin/docs/stable)
git checkout -B docs/stable v1.2.0
git cherry-pick <sha>          # each commit the site still needs
git push --force-with-lease=docs/stable:"$old" origin docs/stable
```

The job also stops when it runs again for a tag that the branch already has
with fixes on top. The branch is right then, and a redeploy by hand publishes
it.

Prereleases leave the stable branch unchanged. The next channel tracks `main`.

The job runs on the release event and on the `workflow_dispatch` the Windows
signing step already fires (`scripts/publish-windows-signed.sh` runs
`gh workflow run release-docs.yml -f tag=<tag>` once the signed assets are on
the release). Two independent triggers reach it, and the second one also
refreshes the download links now that the Windows rows resolve. Both are
idempotent: a branch already at the tag exits early.

## Links from the bowrain docs to the kapi docs

Bowrain's Developer pages link to kapi's next channel
(`https://neokapi.github.io/next/...`), because the Bowrain server deploys
from `main`. Pages about the `kapi-bowrain` plugin's commands link to the
released kapi docs.

## Backport a docs fix to the stable site

Land the fix on `main` first, so the next channel and the following release
carry it, then cherry-pick it onto the branch:

```bash
git fetch origin
git checkout -B docs/stable origin/docs/stable
git cherry-pick <sha>          # the commit as it landed on main
git push origin docs/stable
```

The push starts `docs-kapi.yml` and `deploy-landing.yml` on that branch when the
files it touches match their path filters, which a `web/**` or
`bowrain/web/docs/**` change does. Redeploy by hand otherwise.

Keep the cherry-pick to documentation. The branch is a build input for two
static sites, and anything else on it ships nowhere. A fix that is only on the
branch stops the move at the next release, so land it on `main` as well.

## Redeploy production by hand

```bash
gh workflow run docs-kapi.yml      --ref main -f ref=docs/stable
gh workflow run deploy-landing.yml --ref main -f ref=docs/stable
```

Both read `docs/stable` as it stands. To publish a different release, move the
branch first:

```bash
git push origin "$(git rev-list -n1 v1.2.0):refs/heads/docs/stable"
```

Rebuilding the next channel is a dispatch with no input:

```bash
gh workflow run docs-kapi.yml      --ref main
gh workflow run deploy-landing.yml --ref main
```

## Building a channel locally

```bash
# kapi docs, next channel (the default)
make docs-build-prod NEOKAPI_DOCS_BASE=/next/
# kapi docs, stable channel
cd web && DOCS_BASE_URL=/ DOCS_CHANNEL=stable vpx docusaurus build --locale en

# bowrain docs, next channel
make bowrain-docs-build-prod BOWRAIN_DOCS_BASE=/docs/next/
# bowrain docs, stable channel
make bowrain-docs-build-prod BOWRAIN_DOCS_BASE=/docs/ DOCS_CHANNEL=stable
```

`DOCS_CHANNEL` defaults to `next`. Local builds and PR previews therefore
include the next-channel banner.
