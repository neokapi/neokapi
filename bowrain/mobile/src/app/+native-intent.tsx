// Incoming links. An Explore link (the web explorer's URL, which the app's
// associated domain hands to the app) opens the app's page for the same node;
// every other link, the sign-in redirect among them, passes through as it came.
// The path is also held, so a link that arrives signed out opens once the
// person has signed in (sign-in.tsx).
import { appPathForLink, holdLink } from "../lib/exploreLink";

export function redirectSystemPath({ path }: { path: string; initial: boolean }): string {
  try {
    const app = appPathForLink(path);
    if (!app) return path;
    holdLink(app);
    return app;
  } catch {
    return path;
  }
}
