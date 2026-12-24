import React, { useEffect } from "react";
import useBaseUrl from "@docusaurus/useBaseUrl";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import { readCdnConfig, cdnEnabled, cdnHref } from "@neokapi/docs-shared";
import { configurePlugins } from "@neokapi/kapi-playground/plugins";
import { useKapiPlaygroundConfig } from "../KapiPlayground/config";
import KapiStatus from "./KapiStatus";

// Tells the shared plugin manager where this site serves kapi and its models,
// and shows what is running.
export default function StatusWidget(): React.ReactElement {
  const config = useKapiPlaygroundConfig();
  const { siteConfig, i18n } = useDocusaurusContext();

  // Vision (PP-OCRv5) model base, resolved exactly like the lab pages: CDN when
  // configured, else same-origin /models/vision (mapped back to the root for
  // non-default locales). The bridge's GitHub-release default can't be fetched
  // from a browser (no CORS), so the widget MUST inject this for vision to load.
  const localizedModels = useBaseUrl("/models/vision");
  const cdn = readCdnConfig(siteConfig);
  const visionModelBase = cdnEnabled(cdn)
    ? cdnHref(cdn, `/models/vision/${cdn.modelsVersion}`)
    : i18n.currentLocale === i18n.defaultLocale
      ? localizedModels
      : localizedModels.replace(`/${i18n.currentLocale}/`, "/");

  // Inject the host-resolved asset URLs into the shared manager so a Download
  // here loads the same engine + models the labs use. Idempotent.
  useEffect(() => {
    configurePlugins({
      wasmExecUrl: config.wasmExecUrl,
      wasmUrl: config.wasmUrl,
      storageKey: config.storageKey,
      visionModelBase,
    });
  }, [config.wasmExecUrl, config.wasmUrl, config.storageKey, visionModelBase]);

  return <KapiStatus logo={useBaseUrl("img/logo.png")} />;
}
