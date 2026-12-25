import { useMemo } from "react";
import useBaseUrl from "@docusaurus/useBaseUrl";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import { readCdnConfig, cdnEnabled, cdnHref } from "@neokapi/docs-shared";
import type { KapiPlaygroundConfig } from "@neokapi/kapi-playground";

// Docusaurus adapter: resolve the wasm asset URLs against the site base URL.
// The core kit never resolves these itself (it stays framework-agnostic); the
// host injects them via <KapiPlaygroundProvider config={...}>.
//
// When a CDN origin is configured (cdnBaseUrl customField, from $DOCS_CDN_URL)
// the ~71 MB kapi-cli.wasm + pdfium.wasm are served from the CDN instead of the
// GitHub Pages artifact. The wasm is versioned by path (/wasm/<version>/…, or
// /engine/<version>/… for the published site, see cdn.ts) so it
// can be cached immutably; the runtime derives pdfium.wasm and probes
// `${wasmUrl}.gz` relative to the same versioned directory. Empty origin → the
// assets stay same-origin (the default; unchanged local-dev behavior).
//
// The returned object MUST be referentially stable: consumers (useLabRuntime)
// key their boot effect on it, so a fresh object every render would re-run that
// effect forever (setState-in-effect → "Maximum update depth"). The URLs are
// stable strings, so memoize on them.
export function useKapiPlaygroundConfig(): KapiPlaygroundConfig {
  const { siteConfig } = useDocusaurusContext();
  const cdn = readCdnConfig(siteConfig);
  const onCdn = cdnEnabled(cdn);
  const execLocal = useBaseUrl("/wasm/wasm_exec.js");
  const wasmLocal = useBaseUrl("/wasm/kapi-cli.wasm");
  // wasm rides the CDN only when a concrete version was published: push-to-main
  // sets DOCS_CDN_VERSION to the commit sha (and the CI step uploads that sha's
  // wasm to the CDN). On PR previews and local builds the version is the "dev"
  // sentinel and no wasm was published, so serve it same-origin even when the
  // CDN is on for the already-published assets (videos, vision models, images).
  const wasmOnCdn = onCdn && cdn.version !== "" && cdn.version !== "dev";
  const wasmExecUrl = wasmOnCdn
    ? cdnHref(cdn, `/${cdn.wasmDir}/${cdn.version}/wasm_exec.js`)
    : execLocal;
  const wasmUrl = wasmOnCdn
    ? cdnHref(cdn, `/${cdn.wasmDir}/${cdn.version}/kapi-cli.wasm`)
    : wasmLocal;
  // The engine keeps a reader's workspace in the browser. The stable docs, the
  // preview channel and each pull request preview share an origin and serve
  // different engines, so each keeps its own, keyed by its base URL.
  const storageKey = `kapi-docs:${siteConfig.baseUrl}`;
  return useMemo(() => ({ wasmExecUrl, wasmUrl, storageKey }), [wasmExecUrl, wasmUrl, storageKey]);
}
