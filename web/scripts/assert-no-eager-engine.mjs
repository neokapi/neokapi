#!/usr/bin/env node
// assert-no-eager-engine.mjs — proves the site's no-run-on-load guarantee.
//
// Serves the production build (web/build) and, with Playwright request
// interception, asserts that loading each audited page issues ZERO requests
// for engine/model artifacts (\.wasm / \.onnx, their .gz variants, the
// same-origin /wasm/ + /models/ asset paths, and the known model CDN hosts) —
// then clicks that page's activation gate and asserts the requests DO fire.
//
// Usage: node web/scripts/assert-no-eager-engine.mjs
// Set DOCS_BASE_URL to what the site was built with.
// Exits non-zero (with a per-page report) on any violation.

import path from "node:path";
import { buildDir, repoRoot, withBuiltSite } from "./lib/built-site.mjs";

// A request is an engine/model artifact when it matches any of these. This is
// deliberately broader than "what exists today": any .wasm/.onnx anywhere, the
// site's own artifact paths, and the CDN hosts the bridges pull from
// (onnxruntime-web's runtime from jsdelivr, tokenizer/model weights from
// Hugging Face, the R2 docs CDN's wasm/model prefixes).
const ARTIFACT_PATTERNS = [
  /\.wasm(\.gz)?(\?|$)/i,
  /\.onnx(\.gz)?(\?|$)/i,
  /\/wasm\//i,
  /\/kapi\/engine\//i,
  /\/models\//i,
  /cdn\.jsdelivr\.net\/npm\/onnxruntime-web/i,
  /huggingface\.co/i,
];
const isArtifact = (url) => ARTIFACT_PATTERNS.some((re) => re.test(url));

// ── The audited pages: URL + how to activate that page's gate ───────────────
const PAGES = [
  {
    url: "/",
    label: "landing page",
    gate: {
      description: 'hero "Open the sample" (loads the preview and the engine)',
      click: (page) => page.click('button:has-text("Open the sample")'),
    },
  },
  {
    url: "/kapi/get-started/quickstart",
    label: "docs page with RunnableSnippet embeds",
    gate: {
      description: "first RunnableSnippet ▸ Run (opens the shared modal, bootOnMount)",
      click: (page) => page.click(".kapi-pg-run-btn"),
    },
  },
  {
    url: "/learn",
    label: "learning labs index",
    gate: null, // static index — links only, nothing to activate
  },
  {
    url: "/learn/northsea-project",
    label: "a learning lab page",
    gate: {
      description: 'the poster\'s Play button (".kl-play" boots the shared engine)',
      click: (page) => page.click(".kl-play"),
    },
  },
  {
    url: "/reference/formats/androidxml",
    label: "format reference page with a curated BlockPreview",
    gate: {
      description: 'compact RunGate "Read with kapi" (boots the shared engine)',
      click: (page) => page.click('button:has-text("Read with kapi")'),
    },
  },
  {
    url: "/framework/explorers/vision",
    label: "the vision lab (an explorer lab)",
    gate: {
      description: 'the poster\'s Play button (".kl-play" fetches the PP-OCRv5 ONNX models)',
      click: (page) => page.click(".kl-play"),
    },
  },
];

async function auditPage(browser, site, spec) {
  const context = await browser.newContext();
  const page = await context.newPage();
  const requests = [];
  page.on("request", (r) => requests.push(r.url()));

  await page.goto(site + spec.url, { waitUntil: "networkidle", timeout: 60_000 });
  // Grace period: catch anything a lazy chunk or idle callback might kick off.
  await page.waitForTimeout(3_000);

  const eager = requests.filter(isArtifact);
  const result = {
    url: spec.url,
    label: spec.label,
    total: requests.length,
    eager,
    afterClick: null,
    gate: spec.gate?.description ?? null,
    ok: eager.length === 0,
  };

  if (spec.gate && eager.length === 0) {
    const before = requests.length;
    await spec.gate.click(page);
    // The engine/model fetch fires immediately on activation; poll up to 30 s.
    const deadline = Date.now() + 30_000;
    while (Date.now() < deadline) {
      const fired = requests.slice(before).filter(isArtifact);
      if (fired.length > 0) {
        result.afterClick = fired;
        break;
      }
      await page.waitForTimeout(250);
    }
    if (!result.afterClick) {
      result.ok = false;
      result.afterClick = [];
    }
  }

  await context.close();
  return result;
}

let failed = false;
await withBuiltSite(async (browser, site) => {
  console.log(`# no-eager-engine audit — ${new Date().toISOString()}`);
  console.log(`# serving ${path.relative(repoRoot, buildDir)} at ${site}\n`);
  for (const spec of PAGES) {
    const r = await auditPage(browser, site, spec);
    console.log(`## ${r.url}  (${r.label})`);
    console.log(
      `   requests on load: ${r.total}; engine/model artifacts BEFORE interaction: ${r.eager.length}`,
    );
    if (r.eager.length > 0) {
      failed = true;
      for (const u of r.eager) console.log(`   VIOLATION (eager): ${u}`);
    }
    if (r.gate) {
      if (r.afterClick && r.afterClick.length > 0) {
        console.log(`   gate: ${r.gate}`);
        console.log(`   after click: ${r.afterClick.length} artifact request(s) fired, e.g.`);
        for (const u of r.afterClick.slice(0, 4)) console.log(`     → ${u}`);
      } else if (r.eager.length === 0) {
        failed = true;
        console.log(`   VIOLATION: gate click (${r.gate}) fired NO artifact requests`);
      }
    } else {
      console.log("   gate: none on this page (static index)");
    }
    console.log(`   ${r.ok ? "PASS" : "FAIL"}\n`);
  }
});
console.log(
  failed ? "RESULT: FAIL" : "RESULT: PASS — zero eager engine/model fetches; gates fire on click",
);
process.exit(failed ? 1 : 0);
