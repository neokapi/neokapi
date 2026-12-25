// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  ApiError,
  ApiProvider,
  WorkspaceProvider,
  type ApiAdapter,
  type VoiceProfile,
  type Workspace,
} from "@neokapi/ui";
import { ContextEditorRoute } from "./context-editor";

const activeWorkspace = { id: "w1", slug: "acme", name: "Acme", role: "owner" } as Workspace;
const navigate = vi.fn();

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<object>()),
  useNavigate: () => navigate,
  useParams: () => ({ workspace: "acme", profileId: "docs" }),
  useRouteContext: () => ({ activeWorkspace }),
}));

const opened: VoiceProfile = {
  id: "docs",
  workspace_id: "w1",
  name: "Docs",
  description: "For the manuals.",
  tone: { personality: ["clear"], formality: "formal", emotion: "neutral", humor: "none" },
  style: {
    active_voice: true,
    sentence_length: "short",
    person_pov: "second",
    contractions: "never",
  },
  examples: [],
  version: 1,
  revision: "r1",
  created_at: "",
  updated_at: "",
};
const theirs: VoiceProfile = {
  ...opened,
  description: "For every manual.",
  tone: { ...opened.tone, guidelines: "Short sentences." },
  version: 2,
  revision: "r2",
};

/** Opens the editor, lets the page read a colleague's save, and saves a description. */
async function saveBesideAColleague(updateVoiceProfile: ReturnType<typeof vi.fn>) {
  const user = userEvent.setup();
  const getVoiceProfile = vi.fn().mockResolvedValueOnce(opened).mockResolvedValue(theirs);
  const api = {
    getVoiceProfile,
    updateVoiceProfile,
    listVoiceProfiles: async () => [],
    getWorkspacePermissions: async () => ({
      permissions: [],
      languages: [],
      suggests_voices: false,
    }),
  } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api}>
        <WorkspaceProvider initialWorkspace={activeWorkspace}>
          <ContextEditorRoute />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  const description = await screen.findByLabelText("Description");
  await user.clear(description);
  await user.type(description, "Mine.");
  await act(() => client.invalidateQueries({ queryKey: ["voice profile"] }));
  expect(getVoiceProfile).toHaveBeenCalledTimes(2);
  await user.click(screen.getByRole("button", { name: /Personas/ }));
  await user.click(screen.getByRole("button", { name: "Save Changes" }));
  expect(updateVoiceProfile).toHaveBeenCalledExactlyOnceWith("acme", "docs", {
    changes: [{ field: "description", was: "For the manuals.", now: "Mine." }],
  });
}

describe("a voice that the reader may only suggest a change to", () => {
  beforeEach(() => navigate.mockClear());

  function open(suggests_voices: boolean, updateVoiceProfile = vi.fn()) {
    const api = {
      getVoiceProfile: async () => opened,
      updateVoiceProfile,
      listVoiceProfiles: async () => [],
      getWorkspacePermissions: async () => ({ permissions: [], languages: [], suggests_voices }),
    } as unknown as ApiAdapter;
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <ApiProvider adapter={api}>
          <WorkspaceProvider initialWorkspace={activeWorkspace}>
            <ContextEditorRoute />
          </WorkspaceProvider>
        </ApiProvider>
      </QueryClientProvider>,
    );
  }
  const decides = "A member who manages voice profiles in the whole workspace decides it.";

  it("says who decides before it is saved, and that it waits afterwards", async () => {
    const user = userEvent.setup();
    open(true, vi.fn().mockResolvedValue(null));
    expect(await screen.findByText(new RegExp(decides))).toHaveTextContent(
      "Your change is a suggestion.",
    );
    await user.type(screen.getByLabelText("Description"), " And more.");
    await user.click(screen.getByRole("button", { name: /Personas/ }));
    await user.click(screen.getByRole("button", { name: "Save Changes" }));
    expect(await screen.findByRole("status")).toHaveTextContent(`Suggested. ${decides}`);
    expect(navigate).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Voice profiles" }));
    expect(navigate).toHaveBeenCalled();
  });

  it("says nothing to a member whose change takes effect", async () => {
    open(false);
    await screen.findByLabelText("Description");
    expect(screen.queryByText(new RegExp(decides))).toBeNull();
  });
});

describe("saving a voice while a colleague changes it", () => {
  beforeEach(() => navigate.mockClear());

  it("sends what the person changed in the version they opened", async () => {
    await saveBesideAColleague(vi.fn().mockResolvedValue({ ...theirs, description: "Mine." }));
    await waitFor(() => expect(navigate).toHaveBeenCalled());
  });

  it("stays, and names the setting, when both changed it", async () => {
    const body = {
      code: "both_changed",
      error: "someone else changed the same part of this voice profile after you opened it",
      fields: [
        {
          change: { field: "description", was: "For the manuals.", now: "Mine." },
          theirs: theirs.description,
        },
      ],
      current: theirs,
    };
    await saveBesideAColleague(
      vi
        .fn()
        .mockRejectedValue(
          new ApiError({ message: body.error, status: 409, body, bodyText: JSON.stringify(body) }),
        ),
    );
    const notice = await screen.findByRole("alert");
    expect(notice.textContent).toContain("The voice was not saved");
    expect(notice.textContent).toContain("Someone else changed this after you opened it");
    expect(notice.textContent).toContain("Description");
    expect(navigate).not.toHaveBeenCalled();
  });
});
