import { createMainConfig } from "@neokapi/storybook-config/main";
import { generateQpsCatalog } from "../../../scripts/vite-qps-catalog.mjs";

const config = createMainConfig(
  {
    stories: [
      // Kapi foundations, excluding stories that bowrain/packages/ui also
      // provides, to avoid duplicate story IDs: the editor/ group (TagPalette,
      // InlineCodeLegend, InlinePreview, TagValidationBar) and ui/ErrorNotice
      // (bowrain has its own under packages/ui/src/errors).
      "../../../packages/ui/src/stories/!(editor|ui)/**/*.stories.@(ts|tsx)",
      "../../../packages/ui/src/stories/ui/!(ErrorNotice).stories.@(ts|tsx)",
      "../../../packages/ui/src/stories/*.stories.@(ts|tsx)",
      "../../../packages/flow-editor/src/**/*.stories.@(ts|tsx)",
      "../../../packages/editor-grid/src/**/*.stories.@(ts|tsx)",
      "../../../packages/status-views/src/**/*.stories.@(ts|tsx)",
      "../../../packages/project-screens/src/**/*.stories.@(ts|tsx)",
      "../../../packages/editor/src/**/*.stories.@(ts|tsx)",
      "../../../packages/review/src/**/*.stories.@(ts|tsx)",
      // Bowrain UI components (includes its own editor stories)
      "../../packages/ui/src/**/*.stories.@(ts|tsx)",
      // Bowrain apps
      "../../emails/src/**/*.stories.@(ts|tsx)",
      "../../apps/keycloak-theme/src/**/*.stories.@(ts|tsx)",
      // Shared Bowrain app shell (auth + locale-demand stories moved here).
      "../../packages/app/src/**/*.stories.@(ts|tsx)",
      "../../apps/bowrain/frontend/src/**/*.stories.@(ts|tsx)",
      "../../apps/ctrl/src/**/*.stories.@(ts|tsx)",
    ],
    i18n: true,
  },
  import.meta,
);

// The web shell's catalogs, so a story can be read in a target language: the
// locale toolbar fetches `<base>/translations/<locale>.json`, and without a
// static root there is nothing at that path to fetch. Its qps dictionary is
// build output, regenerated before Storybook builds (make bowrain-app-qps).
config.staticDirs = ["../../apps/web/public"];

const sharedViteFinal = config.viteFinal;
config.viteFinal = async (viteConfig, options) => {
  generateQpsCatalog("bowrain-app-qps");
  return sharedViteFinal ? sharedViteFinal(viteConfig, options) : viteConfig;
};

export default config;
