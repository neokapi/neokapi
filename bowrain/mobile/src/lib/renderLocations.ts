// Where each string of the app renders, recorded from a Maestro run of a
// development build (render locations). With EXPO_PUBLIC_KAPI_RENDER_LOCATIONS=1
// set when Metro starts, every lookup of a string is reported with the route
// being drawn, to the Metro server that serves the bundle; metro.config.js
// writes what it hears to the map the extract config names. Without it, and in
// every release build, nothing here runs.
import { reportRenderLocations, RENDER_LOCATIONS_PATH } from "@neokapi/i18n-react/locations/report";
import { useSegments } from "expo-router";
import { NativeModules } from "react-native";

import { routePattern } from "./routePattern";

const recording = __DEV__ && process.env.EXPO_PUBLIC_KAPI_RENDER_LOCATIONS === "1";

let route = "";

/** The address of the Metro server the bundle came from. */
function metroOrigin(): string | null {
  const scriptURL: unknown = NativeModules.SourceCode?.getConstants?.().scriptURL;
  if (typeof scriptURL !== "string") return null;
  const match = /^(https?:\/\/[^/]+)/.exec(scriptURL);
  return match ? match[1] : null;
}

if (recording) {
  const origin = metroOrigin();
  if (origin) {
    reportRenderLocations({ endpoint: origin + RENDER_LOCATIONS_PATH, route: () => route });
  }
}

/**
 * Keeps the route the reporter records strings at. The root layout calls it,
 * so the route changes before the screen it leads to renders its text.
 */
export function useRenderRoute(): void {
  const segments = useSegments();
  if (recording) route = routePattern(segments);
}
