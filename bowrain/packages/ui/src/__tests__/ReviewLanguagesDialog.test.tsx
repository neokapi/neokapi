import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ReviewLanguagesDialog } from "../components/review/ReviewLanguagesDialog";
import { ApiProvider } from "../context/ApiContext";
import { createMockAdapter, type MockAdapter } from "../stories/mock-adapter";

function draw(adapter: MockAdapter) {
  const on = { onClose: vi.fn(), onSaved: vi.fn() };
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ApiProvider adapter={adapter}>
        <ReviewLanguagesDialog workspaceSlug="demo" projectId="p1" open {...on} />
      </ApiProvider>
    </QueryClientProvider>,
  );
  return on;
}

describe("ReviewLanguagesDialog", () => {
  it("saves the languages that are ticked, in the project's order", async () => {
    const adapter = createMockAdapter();
    const save = vi.spyOn(adapter, "setReviewLanguages");
    const { onClose, onSaved } = draw(adapter);

    const boxes = await screen.findAllByRole("checkbox");
    expect(boxes.map((b) => b.getAttribute("aria-checked"))).toEqual([
      "true",
      "true",
      "false",
      "false",
    ]);
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    await userEvent.click(screen.getByRole("checkbox", { name: /Japanese/ }));
    await userEvent.click(screen.getByRole("checkbox", { name: /French/ }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(save).toHaveBeenCalledWith("demo", "p1", ["de-DE", "ja-JP"]);
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("stays open and says so when the choice is not saved", async () => {
    const adapter = createMockAdapter();
    vi.spyOn(adapter, "setReviewLanguages").mockRejectedValue(new Error("offline"));
    const { onClose } = draw(adapter);
    await userEvent.click(await screen.findByRole("checkbox", { name: /Japanese/ }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("That was not saved")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("offers nothing to a person who reviews nothing", async () => {
    const adapter = createMockAdapter();
    vi.spyOn(adapter, "getReviewLanguages").mockResolvedValue({
      followed: [],
      saved: false,
      allowed: [],
    });
    draw(adapter);
    expect(await screen.findByText("You can’t review translations here.")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).toBeNull();
  });
});
