import type { ApiAdapter, Terms, User } from "@neokapi/ui";
import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { BowrainApp } from "./BowrainApp";
import { sampleApi } from "./stories/sample-workspace";

const terms: Terms = {
  url: "https://example.com/terms",
  privacy_url: "https://example.com/privacy",
  version: "2 June 2026",
  accepted: false,
};

/** Opens Home for a person with these terms. The server keeps what they accept. */
function openHome(first: Terms | undefined, api: Partial<ApiAdapter> = {}) {
  let now = first;
  const acceptTerms = vi.fn(async () => (now = { ...terms, accepted: true }));
  const signOut = vi.fn(async () => {});
  const openExternal = vi.fn();
  render(
    <BowrainApp
      api={sampleApi({
        getCurrentUser: async () =>
          ({
            id: "u-1",
            email: "dana@example.com",
            avatar_url: "",
            onboarded_at: "2026-06-01T00:00:00Z",
            terms: now,
          }) as User,
        acceptTerms,
        ...api,
      })}
      history={createMemoryHistory({ initialEntries: ["/acme"] })}
      platform={{ kind: "desktop", openExternal, signOut }}
    />,
  );
  return { acceptTerms, signOut, openExternal, change: (next: Terms) => (now = next) };
}

const title = "Accept the terms of service";

describe("the terms of service before a workspace", () => {
  afterEach(() => vi.restoreAllMocks());

  it("opens the workspace after the person accepts them", async () => {
    const { acceptTerms, openExternal } = openHome(terms);
    expect(await screen.findByText(title)).toBeInTheDocument();
    expect(screen.queryByTestId("nav-home")).toBeNull();

    await userEvent.click(screen.getByRole("link", { name: "privacy policy" }));
    expect(openExternal).toHaveBeenCalledWith(terms.privacy_url);

    await userEvent.click(screen.getByRole("button", { name: "I accept the terms" }));
    await waitFor(() => expect(screen.queryByText(title)).toBeNull());
    expect(acceptTerms).toHaveBeenCalledExactlyOnceWith(terms.version);
    expect(await screen.findByTestId("nav-home")).toBeInTheDocument();
  });

  it("links to the newer version when the terms changed on the open page", async () => {
    const newer = { ...terms, version: "3 July 2026" };
    const { change } = openHome(terms, {
      acceptTerms: async () => {
        throw new Error("The terms of service have changed.");
      },
    });
    await screen.findByText(title);
    change(newer);
    await userEvent.click(screen.getByRole("button", { name: "I accept the terms" }));
    expect(await screen.findByText("The terms were not accepted")).toBeInTheDocument();
    expect(await screen.findByText(/of 3 July 2026/)).toBeInTheDocument();
  });

  it("has a way out for somebody who does not accept them", async () => {
    const { signOut } = openHome(terms);
    await screen.findByText(title);
    expect(screen.getByRole("button", { name: "Delete account" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Sign out" }));
    await waitFor(() => expect(signOut).toHaveBeenCalledTimes(1));
  });

  it.each([
    ["accepted them", { ...terms, accepted: true }],
    ["is on a server without terms", undefined],
  ])("shows the workspace to a person who %s", async (_, first) => {
    openHome(first);
    expect(await screen.findByTestId("nav-home")).toBeInTheDocument();
    expect(screen.queryByText(title)).toBeNull();
  });
});
