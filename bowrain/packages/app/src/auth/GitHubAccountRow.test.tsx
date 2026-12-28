import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, type ApiAdapter, type GitHubAccount } from "@neokapi/ui";
import { GitHubAccountRow } from "./GitHubAccountRow";

function setup(account: GitHubAccount, overrides: Partial<Record<keyof ApiAdapter, unknown>> = {}) {
  const api = {
    getGitHubAccount: vi.fn().mockResolvedValue(account),
    githubAccountLinkUrl: vi.fn().mockResolvedValue({ url: "https://github.com/login/oauth/x" }),
    unlinkGitHubAccount: vi.fn().mockResolvedValue({ available: true, linked: false }),
    ...overrides,
  } as unknown as ApiAdapter;
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider adapter={api}>
        <GitHubAccountRow />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { api, ...view };
}

describe("GitHubAccountRow", () => {
  it("shows the linked account and unlinks it", async () => {
    const { api } = setup({ available: true, linked: true, login: "ada-gh" });

    await screen.findByText("@ada-gh");
    fireEvent.click(screen.getByRole("button", { name: "Unlink GitHub account" }));
    await waitFor(() => expect(api.unlinkGitHubAccount).toHaveBeenCalled());
    await screen.findByRole("button", { name: "Link GitHub account" });
  });

  it("starts the GitHub sign-in to link an account", async () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    const { api } = setup({ available: true, linked: false });

    fireEvent.click(await screen.findByRole("button", { name: "Link GitHub account" }));
    await waitFor(() => expect(api.githubAccountLinkUrl).toHaveBeenCalled());
    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://github.com/login/oauth/x"));
    vi.unstubAllGlobals();
  });

  it("is absent where the server cannot link accounts", async () => {
    const { api, container } = setup({ available: false, linked: false });

    await waitFor(() => expect(api.getGitHubAccount).toHaveBeenCalled());
    await waitFor(() => expect(container).toBeEmptyDOMElement());
  });
});
