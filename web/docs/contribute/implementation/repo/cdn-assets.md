---
sidebar_position: 1
title: CDN asset offloading (S3 + CloudFront)
description: How the large, immutable docs assets are served from the S3 + CloudFront CDN to keep the GitHub Pages deploy small and fast.
architecture: ../../architecture/assurance/testing-and-documentation.md
---

# CDN asset offloading (S3 + CloudFront)

Implements [Testing and documentation](../../architecture/assurance/testing-and-documentation.md).

The documentation sites deploy to GitHub Pages by pushing the built static
output to `neokapi.github.io`. A few asset families are large and immutable.
The pages fetch them at runtime and do not need them to render:

| Family | Approx. size | Where it's used |
|---|---|---|
| Playground WASM (`kapi-cli.wasm` + `.gz`, `pdfium.wasm`, `sqlite3.wasm` + `.gz`, `wasm_exec.js`) | ~140 MB | The labs, the KBF anatomy page and the structure and layout lab |
| Vision ONNX models (PP-OCRv5 + PP-DocLayoutV3) | ~155 MB | The vision lab |
| Walkthrough videos (`.webm` light/dark + `.jpg` posters) | ~85 MB kapi / ~55 MB bowrain | `ThemedVideo` embeds |

Bundling these into the Pages artifact would make every deploy slow. The
~132 MB layout model would also have to be split into sub-100 MB parts to fit
the GitHub Pages per-file limit. An **S3 origin behind CloudFront**
(`cdn.<domain>`) serves them instead. This keeps the bulk out of the Pages
artifact, and the models ship whole.

The CDN bucket + distribution are provisioned by bowrain-infra (`modules/cdn`,
instantiated in the `50-edge` layer). CORS and the immutable cache behavior are also
defined there, outside this repo.

## Configuration {#opt-in-by-design}

None of this takes effect **until it is configured**. The site reads the CDN
origin from a build-time env var, `DOCS_CDN_URL`, which is exposed to the
frontend as the `cdnBaseUrl` Docusaurus customField. When it is empty (the
default, and the local-dev case), every asset resolves same-origin. The site
uses the CDN only after the `DOCS_CDN_URL` repo variable is set.

The frontend routing is in one shared helper, `@neokapi/docs-shared`'s
`cdn.ts` (`readCdnConfig` / `cdnEnabled` / `cdnHref`). It is called from:

- `packages/docs-shared/src/ThemedVideo.tsx`: video + poster sources
- `web/src/components/KapiPlayground/config.ts`: `wasmUrl` / `wasmExecUrl`
- `web/src/pages/lab/vision.tsx`: the vision lab `modelBase`

## Bucket layout {#bucket-layout}

One bucket serves both sites. Objects are scoped per site to avoid collisions.
The WASM is versioned by commit sha. It can therefore be cached immutably, and a
new deploy never serves a stale binary.

```
<bucket>/
  kapi/
    wasm/<git-sha>/{kapi-cli.wasm, kapi-cli.wasm.gz, pdfium.wasm, sqlite3.wasm, sqlite3.wasm.gz, wasm_exec.js}
    engine/<git-sha>/...  # the same files, for the published site
    models/vision/<version>/{ppocrv5_det.onnx, ppocrv5_rec.onnx, ppocrv5_dict.txt, ppdoclayoutv3.onnx}
    icu/<icu-version>/icu_capi.wasm    # ICU4X (segmentation lab), served application/wasm
    img/...              # screenshots referenced by ThemedImage
    video/...            # .webm + .jpg posters, mirroring web/static/video/
  bowrain/
    img/...              # mirroring bowrain/web/docs/static/img/
    video/...            # mirroring bowrain/web/docs/static/video/
```

Served URLs: `${DOCS_CDN_URL}/kapi/wasm/<sha>/kapi-cli.wasm`, etc.

The bucket deletes every build under `kapi/wasm/` after 30 days. The published
site can stay up longer than that, so its engine goes to `kapi/engine/<sha>/`,
which no rule deletes. `CDN_WASM_DIR` names the directory for the publish script
and `DOCS_CDN_WASM_DIR` for the site build. `docs-kapi.yml` sets both from the
channel.

## Credentials {#credentials}

The CDN origin is a private S3 bucket. Writes use the AWS credential chain, with
**no static access keys**:

- **CI** (`docs-kapi.yml` on push to main): the GitHub Actions **OIDC deploy
  role** (`AWS_DEPLOY_ROLE_ARN`), whose trust is pinned to `main` / the protected
  `prod` environment. bowrain-infra's `deploy-iam` module scopes it to
  `s3:Put/Get/Delete/ListBucket` on the CDN bucket plus
  `cloudfront:CreateInvalidation` on its distribution. PRs cannot assume it.
- **Locally** (desktop publish of videos/models/images): an `aws sso login`
  profile with write access to the bucket.

The publish script reads only:

| Env var | Value |
|---|---|
| `CDN_BUCKET` | S3 CDN origin bucket (`bowrain-<env>-cdn-<region>-<acct>`) |
| `AWS_REGION` | bucket region (default `eu-north-1`) |
| AWS credentials | from the environment (OIDC role in CI, SSO profile locally) |

In GitHub: `DOCS_CDN_URL`, `CDN_BUCKET`, `AWS_DEPLOY_ROLE_ARN`, and `AWS_REGION`
are **repository variables**. No repository secrets are needed for the CDN.

## Publishing {#publishing}

WASM is rebuilt on every docs build, so **CI publishes it** automatically, but
only on **push to main**. The `docs-kapi.yml` build job assumes the OIDC role,
syncs `kapi/wasm/<sha>/` to the CDN, and removes it from the artifact. PRs cannot
assume the deploy role, so PR previews serve their own wasm **same-origin** (the
version is unset → `KapiPlayground/config.ts` falls back). Videos, models and
images still resolve from the CDN by URL.

The other families are published separately from a developer machine. There,
the harness renders the videos/screenshots and `make fetch-vision-models`
stages the model set. The vision models are pinned in the `vision-models-v1`
GitHub release, so the publish target only re-uploads them. Publishing needs the
`aws` CLI (an `aws sso login` session) + `CDN_BUCKET`:

```bash
make publish-cdn-all   # videos + images + vision models, kapi & bowrain → CDN
```

Publish (or run the individual targets below) **before** you set the
`DOCS_CDN_URL` repo variable. After the variable is set, CI builds the sites to
load those assets from the CDN (for push and same-repo PRs). If the assets are
not published first, the deployed and preview sites get 404 errors. WASM is the
exception: CI builds and publishes it, versioned by sha, in the same
push-to-main run.

### Individual targets {#individual-targets}

```bash
# when assets change (needs CDN_BUCKET + an aws SSO session):
make publish-cdn-vision-models     # ONNX models → kapi/models/vision/<web/models.version>/
make publish-cdn-icu               # ICU4X seg wasm   → kapi/icu/<ver>/icu_capi.wasm
make publish-cdn-videos            # web/static/video → kapi/video/
make publish-cdn-bowrain-videos    # bowrain videos  → bowrain/video/
make publish-cdn-images            # web/static/img  → kapi/img/
make publish-cdn-bowrain-images    # bowrain images  → bowrain/img/
make publish-cdn-wasm              # optional manual wasm push (CI does this on push to main)
```

The vision model set is **versioned**: `kapi/models/vision/<version>/`, with the
version pinned in the committed `web/models.version`. To ship a new model set,
publish it under a new version and bump that file. A PR doing so previews the
new models automatically (the vision lab reads the version from the build).

All of these call `scripts/publish-cdn-assets.sh <family>`, which sets the right
`Content-Type` and `Cache-Control` per family. The pre-gzipped `kapi-cli.wasm.gz`
is uploaded as an opaque `application/wasm` blob with **no** `Content-Encoding`.
The runtime decompresses it itself with `DecompressionStream`. A
`Content-Encoding: gzip` header would make the browser decompress it twice, and
the runtime would fall back to the ~76 MB raw binary.

## CI behavior {#ci-behavior}

`docs-kapi.yml` / `docs-bowrain.yml` compute a job-level `CDN_URL` =
`DOCS_CDN_URL` for **push and same-repo PRs** (fork PRs stay same-origin). When
`CDN_URL` is set, the video/model/image assets resolve from the CDN by URL. WASM
has a narrower rule. Only **push to main** publishes it (through the OIDC role)
and sets `DOCS_CDN_VERSION` (= commit sha). On PRs, `DOCS_CDN_VERSION` is empty,
so the playground serves wasm same-origin and the other CDN assets still come
from the CDN.
