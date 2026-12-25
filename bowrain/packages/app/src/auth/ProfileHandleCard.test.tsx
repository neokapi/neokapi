import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, WorkspaceProvider, type ApiAdapter, type Workspace } from "@neokapi/ui";
import { ProfileHandleCard } from "./ProfileHandleCard";

const { navigate, page } = vi.hoisted(() => ({
  navigate: vi.fn(),
  page: { workspace: "" },
}));
vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
  useParams: () => page,
}));

const workspace = (type: string, slug: string) =>
  ({ id: type, slug, name: slug, type }) as Workspace;

const answers: Record<string, { available: boolean; reason?: string }> = {
  "ada-l": { available: true },
  lovelace: { available: false, reason: "reserved" },
  harbour: { available: false, reason: "taken" },
};

const client = new QueryClient();

/** Shows the card of a person whose own workspace has the address `handle`. */
function show(handle?: string, updateWorkspace = vi.fn(), under = "ada") {
  client.clear();
  navigate.mockClear();
  page.workspace = under;
  let me = { id: "u-ada", email: "ada@example.com", avatar_url: "", handle };
  // The workspace route has read the list before the page opens.
  client.setQueryData<Workspace[]>(
    ["workspaces"],
    [
      { ...workspace("personal", "sam"), id: "w-sam", role: "owner" },
      workspace("team", "fernwell"),
      workspace("personal", "ada"),
    ],
  );
  const api = {
    getCurrentUser: vi.fn(() => Promise.resolve(me)),
    checkSlug: vi.fn((slug: string) => Promise.resolve(answers[slug])),
    updateWorkspace: async (slug: string, change: { slug: string }) => {
      const updated = await updateWorkspace(slug, change);
      me = { ...me, handle: updated.slug };
      return updated;
    },
  } as unknown as ApiAdapter;
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api}>
        <WorkspaceProvider>
          <ProfileHandleCard />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return api;
}

/** Opens the settings under the workspace at `under` and types a new handle. */
async function change(to: string, updateWorkspace = vi.fn(), under = "ada") {
  show("ada", updateWorkspace, under);
  fireEvent.click(await screen.findByRole("button", { name: "Change handle" }));
  fireEvent.change(screen.getByLabelText("New handle"), { target: { value: to } });
  return screen.getByRole("button", { name: "Save" });
}

describe("ProfileHandleCard", () => {
  it("saves a new handle and opens the same page there", async () => {
    const update = vi.fn().mockResolvedValue(workspace("personal", "ada-l"));
    const save = await change("ada-l", update);
    await screen.findByText("Available");
    fireEvent.click(save);

    await waitFor(() => expect(navigate).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith("ada", { slug: "ada-l" });
    expect(navigate.mock.calls[0][0]).toMatchObject({
      to: "/$workspace/user-settings",
      params: { workspace: "ada-l" },
    });
  });

  it("shows the person's own handle beside a workspace they co-own", async () => {
    show("ada");
    await screen.findByRole("button", { name: "Change handle" });
    expect(screen.getByText("ada")).toBeInTheDocument();
    expect(screen.queryByText("sam")).toBeNull();
  });

  it("offers nothing to a person who only co-owns somebody else's workspace", async () => {
    const api = show(undefined);
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(api.getCurrentUser).toHaveBeenCalled();
    expect(screen.queryByText("Handle")).toBeNull();
  });

  it("shows the new handle once it is saved", async () => {
    const save = await change("ada-l", vi.fn().mockResolvedValue(workspace("personal", "ada-l")));
    await screen.findByText("Available");
    fireEvent.click(save);

    await screen.findByText("ada-l");
    expect(screen.queryByText("ada")).toBeNull();
  });

  it("knows the new address before it opens it", async () => {
    const save = await change("ada-l", vi.fn().mockResolvedValue(workspace("personal", "ada-l")));
    await screen.findByText("Available");
    const listed: string[] = [];
    navigate.mockImplementation(() => {
      const all = client.getQueryData<Workspace[]>(["workspaces"]) ?? [];
      listed.push(...all.map((w) => w.slug));
    });
    fireEvent.click(save);

    await waitFor(() => expect(listed).toEqual(["sam", "fernwell", "ada-l"]));
  });

  it("stays in another workspace", async () => {
    const save = await change(
      "ada-l",
      vi.fn().mockResolvedValue(workspace("personal", "ada-l")),
      "fernwell",
    );
    await screen.findByText("Available");
    fireEvent.click(save);

    await waitFor(() => expect(screen.queryByLabelText("New handle")).toBeNull());
    expect(navigate).not.toHaveBeenCalled();
  });

  it.each([
    ["harbour", "That handle is not available."],
    ["-ada", /lowercase letters/],
  ])("does not save %s", async (handle, says) => {
    const save = await change(handle);
    await screen.findByText(says);
    expect(save).toBeDisabled();
  });

  it("asks the server about a handle that is reserved, and shows its answer", async () => {
    const save = await change("lovelace", vi.fn().mockRejectedValue(new Error("not available")));
    await screen.findByText(/if it was yours/);
    fireEvent.click(save);

    expect(await screen.findByText("The handle was not changed")).toBeInTheDocument();
    expect(screen.getByLabelText("New handle")).toHaveValue("lovelace");
  });
});
