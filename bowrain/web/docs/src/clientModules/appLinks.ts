// Links from the documentation to the app.
//
// A campaign puts utm_* parameters in the address of the page that it links to.
// Each link to app.bowrain.cloud gets them too, or the documentation as its
// source, when somebody selects it. The links are plain markdown, so one
// listener on the document handles all of them. The site sends nothing itself:
// no script counts visits, so it needs no consent banner.
//
// Client modules also run while the site is built, where there is no document.
import ExecutionEnvironment from "@docusaurus/ExecutionEnvironment";

const APP_HOST = "app.bowrain.cloud";

if (ExecutionEnvironment.canUseDOM) {
  document.addEventListener(
    "click",
    (event) => {
      const anchor = (event.target as Element | null)?.closest?.("a[href]");
      if (!(anchor instanceof HTMLAnchorElement)) return;
      let url: URL;
      try {
        url = new URL(anchor.href);
      } catch {
        return;
      }
      if (url.hostname !== APP_HOST) return;
      const inbound = new URLSearchParams(window.location.search);
      for (const [key, value] of inbound) {
        if (key.startsWith("utm_") && !url.searchParams.has(key)) {
          url.searchParams.set(key, value);
        }
      }
      if (!url.searchParams.has("utm_source")) {
        url.searchParams.set("utm_source", "bowrain-docs");
      }
      if (anchor.href !== url.toString()) anchor.href = url.toString();
    },
    { capture: true },
  );
}
