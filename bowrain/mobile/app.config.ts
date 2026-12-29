// The app's native configuration. ios/ and android/ are generated from this
// file by `expo prebuild` and are never edited by hand; a native setting that
// is not here belongs in a config plugin.
import type { ConfigContext, ExpoConfig } from "expo/config";

import { answerShapes } from "./answer-shapes.js";

// The Bowrain server the app signs in to by default. EAS profiles set it.
// Unset, src/lib/config.ts picks the local stack (`make -C bowrain stack-up`)
// for a development build and Bowrain cloud for a release build. On an
// Android emulator the host machine is 10.0.2.2.
const serverUrl = process.env.EXPO_PUBLIC_BOWRAIN_SERVER_URL || undefined;

// The EAS project @neokapi/bowrain, from `eas init`. The config is dynamic, so
// `eas init` prints these instead of writing them here. Both are public
// identifiers; the environment variables override them.
const easProjectId = process.env.EAS_PROJECT_ID ?? "37119e10-8ed7-40c2-b1ea-c1fad898d0b4";
const easOwner = process.env.EXPO_OWNER ?? "neokapi";

// The web domain whose apple-app-site-association file lists this app
// (bowrain/apps/web/public/.well-known/). Universal links and the https
// sign-in redirect resolve against it. iOS and Maestro make requests to this
// domain, so a build for a local check sets BOWRAIN_LINK_DOMAIN=localhost. A
// build for the store leaves the variable unset.
const webDomain = process.env.BOWRAIN_LINK_DOMAIN || "app.bowrain.cloud";

export default ({ config }: ConfigContext): ExpoConfig => ({
  ...config,
  name: "Bowrain",
  slug: "bowrain",
  owner: easOwner || undefined,
  version: "0.2.0",
  // EAS Update: the production and preview build profiles publish to channels
  // of the same name. The runtime version is a hash of everything that shapes
  // the native app (native dependencies, config plugins, this config), so a
  // build only takes updates made from the same native code. A native change
  // gives a new runtime version, and only a new build takes updates made after
  // it. fingerprint.config.js lists what the hash leaves out.
  runtimeVersion: { policy: "fingerprint" },
  updates: easProjectId ? { url: `https://u.expo.dev/${easProjectId}` } : undefined,
  orientation: "portrait",
  icon: "./assets/images/icon.png",
  // The server's sign-in route accepts a bowrain:// redirect.
  scheme: "bowrain",
  userInterfaceStyle: "automatic",
  ios: {
    bundleIdentifier: "cloud.bowrain.app",
    // An iPad turns and resizes the window freely (Expo then lists all four
    // orientations for it). An iPhone stays in portrait (`orientation` above).
    supportsTablet: true,
    associatedDomains: [`applinks:${webDomain}`, `webcredentials:${webDomain}`],
    infoPlist: {
      // The local stack is plain HTTP; production is HTTPS only.
      NSAppTransportSecurity: { NSAllowsLocalNetworking: true },
      ITSAppUsesNonExemptEncryption: false,
    },
  },
  android: {
    package: "cloud.bowrain.app",
    adaptiveIcon: {
      backgroundColor: "#f8fafc",
      foregroundImage: "./assets/images/android-icon-foreground.png",
      backgroundImage: "./assets/images/android-icon-background.png",
      monochromeImage: "./assets/images/android-icon-monochrome.png",
    },
  },
  plugins: [
    "expo-router",
    "expo-secure-store",
    "expo-sqlite",
    "expo-localization",
    "expo-web-browser",
    [
      "expo-splash-screen",
      {
        // The page background of src/global.css, light and dark.
        backgroundColor: "#f8fafc",
        image: "./assets/images/splash-icon.png",
        imageWidth: 200,
        dark: { backgroundColor: "#11161d" },
      },
    ],
  ],
  experiments: {
    typedRoutes: true,
    reactCompiler: true,
  },
  extra: {
    serverUrl,
    answerShapes: answerShapes(),
    eas: easProjectId ? { projectId: easProjectId } : undefined,
  },
});
