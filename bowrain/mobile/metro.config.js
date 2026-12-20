// Metro for the app inside the pnpm workspace. expo/metro-config detects the
// workspace root and pnpm's isolated layout on its own, so the workspace
// packages the app imports (@neokapi/bowrain-client, @neokapi/kapi-format,
// @neokapi/contract-types) resolve from source through their symlinks.
// withNeokapi puts the @neokapi/i18n-react transform in front of Expo's Babel
// transformer, so the text in a screen's JSX is looked up in the dictionary
// src/lib/translations.ts activates. Uniwind compiles global.css and must wrap
// the config last.
const { getDefaultConfig } = require("expo/metro-config");
const { withNeokapi } = require("@neokapi/i18n-react/metro");
const { withUniwindConfig } = require("uniwind/metro");

let config = withNeokapi(getDefaultConfig(__dirname));

// A render-location run (src/lib/renderLocations.ts) posts the strings the app
// draws here, and Metro writes them to the map the extract config names.
if (process.env.KAPI_RENDER_LOCATIONS) {
  const { withRenderLocations } = require("@neokapi/i18n-react/locations/metro");
  config = withRenderLocations(config, { out: process.env.KAPI_RENDER_LOCATIONS });
}

module.exports = withUniwindConfig(config, {
  cssEntryFile: "./src/global.css",
  dtsFile: "./src/uniwind-types.d.ts",
});
