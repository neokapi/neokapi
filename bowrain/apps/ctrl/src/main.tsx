import "./app.css";
import { createRoot } from "react-dom/client";
import { RouterProvider } from "@tanstack/react-router";
import { QueryClient } from "@tanstack/react-query";
import { router } from "./routes";
import { capturePageview } from "./analytics";
import { applyStoredLocale } from "./i18n";

// Nothing starts analytics here: the router's `requireAuth` does, once an admin
// session is confirmed. Until then `capturePageview` is inert, so an anonymous
// visit writes no identifier and sends no request.
//
// One pageview per navigation (initial load included), carrying the matched
// route pattern rather than the concrete URL.
router.subscribe("onResolved", () => {
  const matches = router.state.matches;
  const leaf = matches[matches.length - 1];
  if (leaf) capturePageview(leaf.routeId);
});

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: 1,
    },
  },
});

// The locale is active before the first render, so no store subscription is needed.
async function bootstrap() {
  await applyStoredLocale();
  createRoot(document.getElementById("root")!).render(
    <RouterProvider router={router} context={{ queryClient }} />,
  );
}

void bootstrap();
