#!/usr/bin/env python3
"""Report the pinned tools that have fallen behind their latest release.

Dependabot keeps package, action and image versions current, and the Go updates
workflow the Go modules. Neither can see a version written into a workflow
`env:` value, a shell script or an action input: the Go toolchain CI installs,
the linter, a native library fetched at build time. Those went stale without
anyone noticing, some for seven minor releases. This script holds one row per
such pin: where it is written, and whom to ask for the latest release.

Two checks, for every row:

  - every place the pin is written agrees with the others (no network needed);
  - the pin is the latest stable release (asks the registry named in the row).

  scripts/check-tool-versions.py             both checks; exit 1 on a finding
  scripts/check-tool-versions.py --offline   the agreement check only
  scripts/check-tool-versions.py --self-test

The weekly Tool versions workflow runs both, and a finding there opens an issue
through scheduled-failure-issue.yml. `make lint` runs the offline check, so a
pull request that raises one copy of a pin and not the others fails at once.

A row whose `note` names a coupling is not a one-line bump: read the note.

A row can carry a hold when a newer release cannot be taken yet:

    "held": {"until": "<condition>", "issue": "#NNNN", "review": "YYYY-MM-DD"}

While a newer release exists and the review date has not come, the row is
reported as HELD, with its condition, and does not fail. On the review date it
fails again, in the offline run (make lint) as well. A hold on a pin that is current fails too, so it is removed. The
review date may be at most 90 days ahead, and every run lists the holds. Holds
were approved by the founder on 2026-11-24; each new hold is named to the
founder when it is added. The libpdfium and whisper.cpp holds were approved
on 2026-12-21.
"""

import argparse
import datetime
import glob
import json
import os
import re
import sys
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

# One row per pin. `where` is a list of (glob, regex); the regex has one group,
# the version, and every match in every file must agree. `latest` is (kind,
# argument) for the registry to ask.
PINS = [
    {
        "name": "Go toolchain",
        "where": [
            (".github/workflows/*.yml", r'go-version:\s*\[?"(\d+\.\d+\.\d+)"'),
            (".github/actions/setup-go-modules/action.yml", r'description: Go version to install\n\s+required: false\n\s+default: "(\d+\.\d+\.\d+)"'),
        ],
        "latest": ("go", ""),
        "note": "Patch releases carry security fixes. The go line in go.mod is a minimum and stays.",
    },
    {
        "name": "golangci-lint",
        "where": [
            (".github/actions/golangci/action.yml", r"version: v(\d+\.\d+\.\d+)"),
            ("Makefile", r"golangci-lint/v2/cmd/golangci-lint@v(\d+\.\d+\.\d+)"),
        ],
        "latest": ("github-release", "golangci/golangci-lint"),
        "note": "A new release brings new linter versions: run make check and fix what it reports in the same change.",
    },
    {
        "name": "Vite+",
        "where": [
            ("pnpm-workspace.yaml", r"^  vite-plus: (\d+\.\d+\.\d+)$"),
            (".github/actions/setup-node-ui/action.yml", r'version: "(\d+\.\d+\.\d+)"'),
            (".github/workflows/dependabot-pnpm-relock.yml", r'version: "(\d+\.\d+\.\d+)"'),
            (".github/workflows/publish-npm.yml", r'version: "(\d+\.\d+\.\d+)"'),
        ],
        "latest": ("npm", "vite-plus"),
        "note": "Moves with the `vite` alias in pnpm-workspace.yaml, which names the core version this release depends on (`npm view vite-plus@<version> dependencies.vite`), not the vite-plus version. `vp migrate` moves both; scripts/audit-vite-alias.sh --installed checks them.",
    },
    {
        "name": "pnpm",
        "where": [
            ("package.json", r'"packageManager": "pnpm@(\d+\.\d+\.\d+)"'),
            ("bowrain/e2e/cloud/package.json", r'"packageManager": "pnpm@(\d+\.\d+\.\d+)"'),
            ("bowrain/web/docs/package.json", r'"packageManager": "pnpm@(\d+\.\d+\.\d+)"'),
            ("harness/package.json", r'"packageManager": "pnpm@(\d+\.\d+\.\d+)"'),
        ],
        "latest": ("npm", "pnpm"),
        "note": "Each standalone tree re-locks with its own vp install. Re-resolve the root lockfile and run scripts/check-lockfile-idempotent.sh.",
    },
    {
        "name": "Node.js in CI",
        "where": [
            (".github/workflows/*.yml", r'node-version: "(\d+)"'),
            (".github/actions/setup-node-ui/action.yml", r'description: Node.js version to install\n\s+required: false\n\s+default: "(\d+)"'),
        ],
        "latest": ("node-lts", ""),
        "note": "The newest LTS major. The Docker builds pin Node separately; Dependabot tracks those.",
    },
    {
        "name": "protoc-gen-go",
        "where": [
            ("Makefile", r"protoc-gen-go@v(\d+\.\d+\.\d+)"),
            ("core/**/*.pb.go", r"^//\s+protoc-gen-go v(\d+\.\d+\.\d+)$"),
            ("bowrain/proto/**/*.pb.go", r"^//\s+protoc-gen-go v(\d+\.\d+\.\d+)$"),
        ],
        "latest": ("go-module", "google.golang.org/protobuf"),
        "note": "Regenerate every *.pb.go with the new version (make proto) in the same change, so the headers and `make tools` agree.",
    },
    {
        "name": "protoc",
        "where": [
            ("Makefile", r"^PROTOC_VERSION := (\d+\.\d+)$"),
            ("bowrain/Makefile", r"^PROTOC_VERSION := (\d+\.\d+)$"),
            ("core/**/*.pb.go", r"^//\s+(?:- )?protoc +v\d+\.(\d+\.\d+)$"),
            ("bowrain/proto/**/*.pb.go", r"^//\s+(?:- )?protoc +v\d+\.(\d+\.\d+)$"),
        ],
        "latest": ("github-release", "protocolbuffers/protobuf"),
        "note": "Install the new protoc release, raise PROTOC_VERSION in both Makefiles, and regenerate every *.pb.go (make proto) in the same change. The headers write it as v<runtime major>.<release>.",
    },
    {
        "name": "protoc-gen-go-grpc",
        "where": [
            ("Makefile", r"protoc-gen-go-grpc@v(\d+\.\d+\.\d+)"),
            ("core/**/*_grpc.pb.go", r"^// - protoc-gen-go-grpc v(\d+\.\d+\.\d+)$"),
            ("bowrain/proto/**/*_grpc.pb.go", r"^// - protoc-gen-go-grpc v(\d+\.\d+\.\d+)$"),
        ],
        "latest": ("go-module", "google.golang.org/grpc/cmd/protoc-gen-go-grpc"),
        "note": "Regenerate every *_grpc.pb.go with the new version (make proto) in the same change.",
    },
    {
        "name": "onnxruntime",
        "where": [
            ("scripts/fetch-onnxruntime.sh", r'readonly DEFAULT_VERSION="(\d+\.\d+\.\d+)"'),
            (".github/workflows/*.yml", r'ONNXRUNTIME_VERSION: "(\d+\.\d+\.\d+)"'),
        ],
        "latest": ("nuget", "microsoft.ml.onnxruntime"),
        "note": "Coupled: the version must be the one the onnxruntime_go release below was built for (its ORT_API_VERSION), and scripts/fetch-onnxruntime.sh needs the new SHA-256. Run the nightly vision jobs and a release dry run on the branch.",
        "held": {
            "until": "a yalue/onnxruntime_go release vendors the onnxruntime 1.32 C API (ORT_API_VERSION 32)",
            "issue": "#3838",
            "review": "2027-01-15",
        },
    },
    {
        "name": "onnxruntime_go binding",
        "where": [("plugins/*/go.mod", r"github\.com/yalue/onnxruntime_go v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "github.com/yalue/onnxruntime_go"),
        "note": "Coupled with onnxruntime above; raise the two together.",
    },
    {
        "name": "tokenizers",
        "where": [
            ("scripts/fetch-tokenizers.sh", r'readonly DEFAULT_VERSION="(\d+\.\d+\.\d+)"'),
            ("plugins/*/go.mod", r"github\.com/daulet/tokenizers v(\d+\.\d+\.\d+)"),
        ],
        "latest": ("github-release", "daulet/tokenizers"),
        "note": "The Go module and the static library the release workflows download move together. scripts/fetch-tokenizers.sh needs the tag's commit and the SHA-256 of every prebuilt archive. Dry-run the sat release.",
    },
    {
        "name": "Rust toolchain (Windows tokenizers build)",
        "where": [(".github/workflows/*.yml", r'uses: dtolnay/rust-toolchain@[0-9a-f]{40}\n\s+with:\n\s+toolchain: "(\d+\.\d+\.\d+)"')],
        "latest": ("github-release", "rust-lang/rust"),
        "note": "Builds the tokenizers static library on the Windows legs of release-sat.yml and release-check.yml. Dry-run the sat release.",
    },
    {
        "name": "libpdfium",
        "where": [
            ("scripts/fetch-pdfium.sh", r'readonly DEFAULT_RELEASE="chromium/(\d+)"'),
            (".github/workflows/*.yml", r'PDFIUM_RELEASE: "?chromium/(\d+)'),
        ],
        "latest": ("github-release", "bblanchon/pdfium-binaries"),
        "note": "Coupled: the release must be the one the go-pdfium version in plugins/pdfium/go.mod builds against, and scripts/fetch-pdfium.sh needs the SHA-256 of every platform archive. Dry-run release-pdfium.yml and the nightly PDF job.",
        "held": {
            "until": "a klippa-app/go-pdfium release builds against a PDFium release past chromium/8193 (its CI matrix and PDFIUM_EXPERIMENTAL_VERSION name 8193)",
            "issue": "#3838",
            "review": "2027-01-15",
        },
    },
    {
        "name": "ICU (static build)",
        "where": [("scripts/build-icu-static.sh", r'ICU_VERSION="\$\{ICU_VERSION:-(\d+\.\d+)\}"')],
        "latest": ("github-release", "unicode-org/icu"),
        "note": "A new ICU changes segmentation and collation data: run the segmentation parity tests. scripts/build-icu-static.sh needs the SHA-256 of the sources tarball and the data zip, and its smoke check must pass.",
    },
    {
        "name": "whisper.cpp",
        "where": [(".github/workflows/release-asr.yml", r'WHISPER_CPP_VERSION: "v(\d+\.\d+\.\d+)"')],
        "latest": ("github-tag", "ggml-org/whisper.cpp"),
        "note": "Coupled: upstream publishes prebuilt binaries under a build tag (b<number>), not under the version tag. Raise WHISPER_CPP_BUILD to the build tag cut from the same commit, WHISPER_CPP_COMMIT to that commit, and every sha256 in the matrix; the workflow's pin check fails when the two tags name different commits. Dry-run release-asr.yml.",
        "held": {
            "until": "a whisper.cpp build tag (b<number>) with prebuilt binaries names the commit of a release newer than v1.9.5 (v1.9.6 is build tag b5907 plus one commit, with no build tag of its own)",
            "issue": "#3838",
            "review": "2027-01-15",
        },
    },
    {
        "name": "Trivy (container scan)",
        "where": [(".github/workflows/container-scan.yml", r"uses: aquasecurity/trivy-action@[0-9a-f]{40}\n(?:\s+.*\n)*?\s+version: v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "github.com/aquasecurity/trivy"),
        "note": "The scanner version is set beside the action's pinned commit. Take a newer one together with the trivy-action commit that defaults to it, and compare a dispatch's findings before and after.",
    },
    {
        "name": "Keycloak image",
        "where": [("bowrain/docker/keycloak/Dockerfile", r"FROM quay\.io/keycloak/keycloak:(\d+\.\d+\.\d+)-\d+")],
        "latest": ("github-release", "keycloak/keycloak"),
        "note": "Update the Keycloak version and digest in the Dockerfile and the Compose files. Check the Trivy exceptions against the new image, build the theme and sign in on the local stack.",
    },
    {
        "name": "actionlint",
        "where": [(".github/workflows/ci.yml", r"actionlint/cmd/actionlint@v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "github.com/rhysd/actionlint"),
        "note": "",
    },
    {
        "name": "nfpm",
        "where": [(".github/workflows/release.yml", r"nfpm/v2/cmd/nfpm@v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "github.com/goreleaser/nfpm/v2"),
        "note": "Build the deb and rpm with both versions and compare the file list and control fields.",
    },
    {
        "name": "govulncheck",
        "where": [("scripts/govulncheck.py", r"cmd/govulncheck@v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "golang.org/x/vuln"),
        "note": "scripts/govulncheck.py reads the scanner's JSON: check PROTOCOL and RECORDS there against the new release.",
    },
    {
        "name": "cosign",
        "where": [(".github/workflows/*.yml", r"cosign/v2/cmd/cosign@v(\d+\.\d+\.\d+)")],
        "latest": ("go-module", "github.com/sigstore/cosign/v2"),
        "note": "",
    },
    {
        "name": "setup-vp action",
        "where": [(".github/**/*.yml", r"voidzero-dev/setup-vp@v(\d+\.\d+\.\d+)")],
        "latest": ("github-release", "voidzero-dev/setup-vp"),
        "note": "Dependabot raises this one; the row keeps its copies equal.",
    },
    {
        "name": "Versity S3 gateway image",
        "where": [
            ("bowrain/compose*.yaml", r"versity/versitygw:v?([\w.]+)"),
            ("bowrain/deploy/docker/compose.yaml", r"versity/versitygw:v?([\w.]+)"),
            ("bowrain/testutil/testimage/testimage.go", r"versity/versitygw:v?([\w.]+)"),
            (".github/workflows/mirror-images.yml", r"default: v(\d+\.\d+\.\d+)"),
        ],
        "latest": ("github-release", "versity/versitygw"),
        "note": "The local stack and the blob store tests run the same server: raise testimage.go with the compose file, then run the s3blob tests.",
    },
    {
        "name": "BuildKit image",
        "where": [(".github/workflows/*.yml", r"image=ghcr\.io/neokapi/buildkit:v(\d+\.\d+\.\d+)@sha256:[0-9a-f]{64}")],
        "latest": ("github-release", "moby/buildkit"),
        "note": "Mirror the new version first (mirror-images.yml), then change the version and the digest in every workflow.",
    },
    {
        "name": "AWS CLI image",
        "where": [
            ("bowrain/compose*.yaml", r"amazon/aws-cli:([\w.]+)"),
            ("bowrain/deploy/docker/compose.yaml", r"amazon/aws-cli:([\w.]+)"),
        ],
        "latest": ("github-tag", "aws/aws-cli"),
        "note": "Dependabot raises the compose files; the row keeps every copy equal and none on latest.",
    },
    {
        "name": "Traefik image",
        "where": [
            ("bowrain/compose*.yaml", r"image: traefik:v?([\w.]+)"),
            ("bowrain/deploy/docker/compose.yaml", r"image: traefik:v?([\w.]+)"),
        ],
        "latest": ("github-release", "traefik/traefik"),
        "note": "Pinned to a minor release, so patch releases arrive on the next pull.",
    },
    {
        "name": "ElasticMQ image",
        "where": [
            ("bowrain/compose*.yaml", r"softwaremill/elasticmq-native:([\w.]+)"),
            ("bowrain/deploy/docker/compose.yaml", r"softwaremill/elasticmq-native:([\w.]+)"),
            ("bowrain/testutil/testimage/testimage.go", r"softwaremill/elasticmq-native:([\w.]+)"),
        ],
        "latest": ("github-tag", "softwaremill/elasticmq"),
        "note": "The local stack and the job queue tests run the same server: raise testimage.go with the compose files.",
    },
]


def numbers(version):
    """The integers of a version, for comparison: '1.27.4' -> (1, 27, 4)."""
    return tuple(int(part) for part in re.findall(r"\d+", version))


def stable(tag):
    """The version in a release tag, or None for a pre-release or a build tag."""
    match = re.fullmatch(r"(?:v|release-|chromium/|go)?(\d+(?:[.-]\d+)*)", tag)
    return match.group(1).replace("-", ".") if match else None


def read_pin(row, root=ROOT):
    """Return {version: [places]} for every place the row's pin is written."""
    found = {}
    for pattern, regex in row["where"]:
        for name in sorted(glob.glob(str(root / pattern), recursive=True)):
            text = Path(name).read_text(encoding="utf-8")
            for match in re.finditer(regex, text, re.M):
                line = text.count("\n", 0, match.start(1)) + 1
                found.setdefault(match.group(1), []).append(f"{Path(name).relative_to(root)}:{line}")
    return found


def fetch(url):
    request = urllib.request.Request(url, headers={"User-Agent": "tool-version-check", "Accept": "application/json"})
    token = os.environ.get("GITHUB_TOKEN")
    if token and url.startswith("https://api.github.com/"):
        request.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def newest(versions):
    """The highest stable version among release tags."""
    candidates = [version for version in map(stable, versions) if version]
    return max(candidates, key=numbers) if candidates else None


def latest(kind, argument):
    """Ask the registry for the latest stable release."""
    if kind == "go":
        return newest(release["version"] for release in fetch("https://go.dev/dl/?mode=json") if release.get("stable"))
    if kind == "github-release":
        return stable(fetch(f"https://api.github.com/repos/{argument}/releases/latest")["tag_name"])
    if kind == "github-tag":
        return newest(tag["name"] for tag in fetch(f"https://api.github.com/repos/{argument}/tags?per_page=100"))
    if kind == "npm":
        return fetch(f"https://registry.npmjs.org/{argument}/latest")["version"]
    if kind == "go-module":
        return stable(fetch(f"https://proxy.golang.org/{argument}/@latest")["Version"])
    if kind == "nuget":
        return newest(fetch(f"https://api.nuget.org/v3-flatcontainer/{argument}/index.json")["versions"])
    if kind == "node-lts":
        return newest(release["version"].split(".")[0] for release in fetch("https://nodejs.org/dist/index.json") if release.get("lts"))
    raise ValueError(f"unknown registry kind {kind}")


def behind(pinned, upstream):
    """Whether the pin is older than upstream, compared to the pin's precision."""
    have, want = numbers(pinned), numbers(upstream)
    return have < want[: len(have)]


HOLD_DAYS = 90


def hold_problems(hold, today):
    """Why a hold is malformed or too long; empty when it is well formed."""
    out = []
    if not str(hold.get("until", "")).strip():
        out.append("names no condition (until)")
    if not re.fullmatch(r"#\d+", str(hold.get("issue", ""))):
        out.append("links no issue (issue: \"#NNNN\")")
    try:
        review = datetime.date.fromisoformat(str(hold.get("review", "")))
    except ValueError:
        return out + ["has no review date (review: YYYY-MM-DD)"]
    if (review - today).days > HOLD_DAYS:
        out.append(f"has a review date ({review}) more than {HOLD_DAYS} days ahead")
    return out


def check(rows, offline, ask=latest, root=ROOT, today=None):
    """Return (report lines, finding lines) for the rows."""
    today = today or datetime.date.today()
    report, findings = [], []
    for row in rows:
        hold = row.get("held")
        if hold:
            problems = hold_problems(hold, today)
            if problems:
                findings.append(f"{row['name']}: the hold {'; '.join(problems)}")
                continue
        found = read_pin(row, root)
        if not found:
            findings.append(f"{row['name']}: no pin found. The pattern in scripts/check-tool-versions.py no longer matches the tree.")
            continue
        if len(found) > 1:
            places = "; ".join(f"{version} at {', '.join(where[:3])}" for version, where in sorted(found.items()))
            findings.append(f"{row['name']}: the copies of this pin disagree: {places}")
            continue
        pinned = next(iter(found))
        if offline:
            if hold and datetime.date.fromisoformat(hold["review"]) <= today:
                findings.append(f"{row['name']}: the hold ({hold['issue']}) reached its review date {hold['review']}: take the release, or renew the hold with the founder")
                continue
            held = f"; HELD until {hold['until']} ({hold['issue']}, review {hold['review']})" if hold else ""
            report.append(f"{row['name']}: {pinned} ({len(found[pinned])} place(s)){held}")
            continue
        try:
            upstream = ask(*row["latest"])
        except Exception as error:  # noqa: BLE001 - one registry failing must not hide the other rows
            findings.append(f"{row['name']}: could not ask for the latest release: {error}")
            continue
        if not upstream:
            findings.append(f"{row['name']}: the registry returned no stable release")
        elif behind(pinned, upstream):
            if hold and datetime.date.fromisoformat(hold["review"]) > today:
                report.append(f"{row['name']}: HELD at {pinned}, latest {upstream}, until {hold['until']} ({hold['issue']}, review {hold['review']})")
                continue
            expired = f"\n    The hold ({hold['issue']}) reached its review date {hold['review']}: take the release, or renew the hold with the founder." if hold else ""
            note = f"\n    {row['note']}" if row["note"] else ""
            findings.append(f"{row['name']}: pinned {pinned}, latest {upstream} ({found[pinned][0]} and {len(found[pinned]) - 1} more){note}{expired}")
        elif hold:
            findings.append(f"{row['name']}: {pinned} is current (latest {upstream}), so its hold ({hold['issue']}) is no longer needed: remove it")
        else:
            report.append(f"{row['name']}: {pinned} is current (latest {upstream})")
    return report, findings


def self_test():
    import tempfile

    assert numbers("1.27.4") == (1, 27, 4)
    for tag, want in [("v2.14.0", "2.14.0"), ("release-79-1", "79.1"), ("chromium/8165", "8165"), ("go1.27.4", "1.27.4"), ("b5907", None), ("v3.2.0-rc.1", None), ("1.31.0-dev.20260911", None)]:
        assert stable(tag) == want, (tag, stable(tag))
    assert newest(["v1.9.1", "b5907", "v1.9.5", "v1.10.0-rc1"]) == "1.9.5"
    assert behind("1.27.1", "1.27.4") and not behind("1.27.4", "1.27.4") and not behind("1.28.0", "1.27.9")
    assert behind("22", "24.11.1") and not behind("24", "24.11.1") and behind("78.3", "79.1")

    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root / "a").mkdir()
        (root / "a/one.yml").write_text('x: 1\nTOOL_VERSION: "1.2.3"\n', encoding="utf-8")
        (root / "a/two.yml").write_text('TOOL_VERSION: "1.2.3"\n', encoding="utf-8")
        row = {"name": "tool", "where": [("a/*.yml", r'TOOL_VERSION: "(\d+\.\d+\.\d+)"')], "latest": ("npm", "tool"), "note": "read me"}
        assert read_pin(row, root) == {"1.2.3": ["a/one.yml:2", "a/two.yml:1"]}

        report, findings = check([row], offline=False, ask=lambda kind, argument: "1.2.3", root=root)
        assert not findings and "is current" in report[0], (report, findings)
        report, findings = check([row], offline=False, ask=lambda kind, argument: "1.3.0", root=root)
        assert len(findings) == 1 and "pinned 1.2.3, latest 1.3.0" in findings[0] and "read me" in findings[0], findings

        def unreachable(kind, argument):
            raise OSError("no network")

        report, findings = check([row], offline=False, ask=unreachable, root=root)
        assert len(findings) == 1 and "could not ask" in findings[0], findings
        report, findings = check([row], offline=True, ask=unreachable, root=root)
        assert not findings, findings

        (root / "a/two.yml").write_text('TOOL_VERSION: "1.2.4"\n', encoding="utf-8")
        report, findings = check([row], offline=True, root=root)
        assert len(findings) == 1 and "disagree" in findings[0], findings

        missing = dict(row, where=[("a/*.yml", r"NOT_THERE: (\d+)")])
        report, findings = check([missing], offline=True, root=root)
        assert len(findings) == 1 and "no pin found" in findings[0], findings

        # Holds.
        today = datetime.date(2026, 11, 24)
        held = dict(row, held={"until": "the binding supports it", "issue": "#3838", "review": "2027-01-15"})
        newer = lambda kind, argument: "1.3.0"  # noqa: E731
        same = lambda kind, argument: "1.2.3"  # noqa: E731
        (root / "a/two.yml").write_text('TOOL_VERSION: "1.2.3"\n', encoding="utf-8")
        report, findings = check([held], offline=False, ask=newer, root=root, today=today)
        assert not findings and "HELD at 1.2.3, latest 1.3.0" in report[0] and "#3838" in report[0], (report, findings)
        report, findings = check([held], offline=True, root=root, today=today)
        assert not findings and "HELD until the binding supports it" in report[0], (report, findings)
        report, findings = check([held], offline=False, ask=newer, root=root, today=datetime.date(2027, 1, 15))
        assert len(findings) == 1 and "reached its review date" in findings[0], findings
        report, findings = check([held], offline=True, root=root, today=datetime.date(2027, 1, 15))
        assert len(findings) == 1 and "reached its review date" in findings[0], ("offline", findings)
        report, findings = check([held], offline=False, ask=same, root=root, today=today)
        assert len(findings) == 1 and "no longer needed" in findings[0], findings
        for bad, why in [({"issue": "#1", "review": "2027-01-01"}, "names no condition"),
                         ({"until": "x", "review": "2027-01-01"}, "links no issue"),
                         ({"until": "x", "issue": "#1"}, "no review date"),
                         ({"until": "x", "issue": "#1", "review": "2027-03-01"}, "more than 90 days ahead")]:
            report, findings = check([dict(row, held=bad)], offline=True, root=root, today=today)
            assert len(findings) == 1 and why in findings[0], (bad, findings)
        report, findings = check([dict(row, held={"until": "x", "issue": "#1", "review": "2027-02-22"})], offline=True, root=root, today=today)
        assert not findings, findings  # exactly 90 days ahead is allowed

    # Every real row still finds its pin in this tree, with one value.
    report, findings = check(PINS, offline=True)
    assert not findings, findings
    print("check-tool-versions: self-test passed")


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--offline", action="store_true", help="check only that the copies of each pin agree")
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return 0
    report, findings = check(PINS, args.offline)
    for line in report:
        print(line)
    holds = [r for r in PINS if r.get("held")]
    if holds:
        print("holds: " + "; ".join(f"{r['name']} until {r['held']['until']} ({r['held']['issue']}, review {r['held']['review']})" for r in holds))
    if findings:
        print("\n" + "\n".join(findings), file=sys.stderr)
        print(f"\ncheck-tool-versions: {len(findings)} pin(s) need attention", file=sys.stderr)
        return 1
    print("check-tool-versions: every pin agrees" + ("" if args.offline else " and is current"))
    return 0


if __name__ == "__main__":
    sys.exit(main())
