import { describe, it, expect, afterEach } from "vite-plus/test";
import { render, screen, cleanup } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CacheFreshness } from "./CacheFreshness";

/** Render the indicator over one cached query fetched now with `staleTime`. */
function renderWithStaleTime(staleTime: number) {
  const client = new QueryClient();
  client.getQueryCache().build(client, { queryKey: ["pulse", "x"], staleTime });
  client.setQueryData(["pulse", "x"], { ok: true });
  render(
    <QueryClientProvider client={client}>
      <CacheFreshness queryKeyPrefix={["pulse"]} />
    </QueryClientProvider>,
  );
  return screen.getByText(/Updated/).textContent ?? "";
}

describe("CacheFreshness", () => {
  afterEach(cleanup);

  it("words a refresh due inside the minute as under a minute, not now", () => {
    const text = renderWithStaleTime(30_000);
    expect(text).toContain("refreshes in under a minute");
    expect(text).not.toContain("refreshes now");
  });

  it("names a later refresh by its distance", () => {
    expect(renderWithStaleTime(5.5 * 60_000)).toContain("refreshes in 5 minutes");
  });

  it("names no refresh for a query that never goes stale", () => {
    expect(renderWithStaleTime(Infinity)).not.toContain("refreshes");
  });
});
