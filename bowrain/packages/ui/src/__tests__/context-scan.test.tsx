import { describe, it, expect, vi, beforeAll } from "vite-plus/test";
import type { ReactNode } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";
import type { Workspace, ContextScanJob } from "../types/api";
import type { VoiceProfile } from "../voice/types";
import { ContextScanInput } from "../context-scan/ContextScanInput";
import { ContextScanProgress } from "../context-scan/ContextScanProgress";
import { ContextScanReview } from "../context-scan/ContextScanReview";
import { ContextScanLiveTester } from "../context-scan/ContextScanLiveTester";
import { ContextScanAxes } from "../context-scan/ContextScanAxes";
import { contextScanPollInterval } from "../hooks/useContextScanApi";
import {
  createMockAdapter,
  sampleContextScanDraft,
  sampleCollection,
} from "../stories/mock-adapter";
import { sampleProject } from "../stories/fixtures";
import type { MockAdapter } from "../stories/mock-adapter";
import { scanVoice } from "../context-scan/artefacts";

// jsdom lacks the pointer APIs Radix Select relies on, so a trigger click
// throws before the listbox opens.
beforeAll(() => {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= vi.fn();
  Element.prototype.releasePointerCapture ??= vi.fn();
  Element.prototype.scrollIntoView ??= vi.fn();
});

const workspace: Workspace = {
  id: "ws-1",
  name: "Demo",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function renderWithProviders(ui: ReactNode, adapter: ApiAdapter) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={workspace}>{ui}</WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
}

// ---------------------------------------------------------------------------
// ContextScanInput
// ---------------------------------------------------------------------------

// The fixture is a list of artefacts at points, so these tests read it the way
// the component does — by kind — rather than by position.
const sampleScanProfile = scanVoice(sampleContextScanDraft)!.profile;

describe("ContextScanInput", () => {
  it("requires at least one source before the scan can start", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    const onStarted = vi.fn();
    renderWithProviders(<ContextScanInput onStarted={onStarted} />, adapter);

    const start = screen.getByTestId("context-scan-start");
    expect(start).toBeDisabled();
    expect(screen.getByText("Add at least one source to start.")).toBeInTheDocument();

    await user.type(screen.getByTestId("context-scan-input"), "We write plainly.");
    expect(start).toBeEnabled();

    await user.click(start);
    await waitFor(() => expect(onStarted).toHaveBeenCalledTimes(1));
    expect(adapter.startContextScanCalls).toEqual([{ paste_text: "We write plainly." }]);
    // No files were attached, so no upload round-trip happened.
    expect(adapter.uploadContextScanSourcesCalls).toEqual([]);
  });

  it("validates https-only links and caps the list", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    renderWithProviders(<ContextScanInput onStarted={vi.fn()} />, adapter);

    const urlInput = screen.getByTestId("context-scan-url-input");
    await user.type(urlInput, "http://insecure.example{Enter}");
    expect(screen.getByText("Only https:// links can be fetched.")).toBeInTheDocument();

    await user.clear(urlInput);
    await user.type(urlInput, "https://acme.example/about{Enter}");
    expect(screen.getByText("https://acme.example/about")).toBeInTheDocument();
  });

  it("uploads files first and shows per-file skipped reasons", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    const onStarted = vi.fn();
    const { container } = renderWithProviders(<ContextScanInput onStarted={onStarted} />, adapter);

    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]');
    expect(fileInput).not.toBeNull();
    const guide = new File(["voice guide"], "brand-guide.docx", {
      type: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    });
    const deck = new File(["deck"], "pitch-deck.pdf", { type: "application/pdf" });
    await user.upload(fileInput!, [guide, deck]);

    expect(screen.getByText("brand-guide.docx")).toBeInTheDocument();
    expect(screen.getByText("pitch-deck.pdf")).toBeInTheDocument();

    await user.click(screen.getByTestId("context-scan-start"));

    // The pdf comes back skipped with the deferred-extractor reason, and the
    // start PAUSES: proceeding now would navigate to the job page and unmount
    // this panel before the reasons can be read.
    await waitFor(() => expect(screen.getByText("Some files were skipped")).toBeInTheDocument());
    expect(
      screen.getByText(/unsupported \(deferred: needs pdf\/pptx text extractor\)/),
    ).toBeInTheDocument();
    expect(onStarted).not.toHaveBeenCalled();
    expect(adapter.startContextScanCalls).toEqual([]);

    // A second, explicit click confirms and starts without re-uploading; only
    // the accepted file's blob key goes into the scan request.
    const start = screen.getByTestId("context-scan-start");
    expect(start).toHaveTextContent("Start anyway");
    await user.click(start);
    await waitFor(() => expect(onStarted).toHaveBeenCalledTimes(1));
    expect(adapter.uploadContextScanSourcesCalls).toEqual([["brand-guide.docx", "pitch-deck.pdf"]]);
    expect(adapter.startContextScanCalls).toEqual([{ upload_keys: ["blob-brand-guide.docx"] }]);
    expect(onStarted).toHaveBeenCalledWith("scan-1", {
      upload_keys: ["blob-brand-guide.docx"],
    });
  });

  it("does not start when every file is skipped and no other source exists", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    const onStarted = vi.fn();
    const { container } = renderWithProviders(<ContextScanInput onStarted={onStarted} />, adapter);

    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]');
    await user.upload(fileInput!, [new File(["x"], "deck.pdf", { type: "application/pdf" })]);
    await user.click(screen.getByTestId("context-scan-start"));

    await waitFor(() =>
      expect(
        screen.getByText("None of the files could be read. Add another source to start the scan."),
      ).toBeInTheDocument(),
    );
    expect(onStarted).not.toHaveBeenCalled();
    expect(adapter.startContextScanCalls).toEqual([]);
  });
});

// ---------------------------------------------------------------------------
// ContextScanProgress
// ---------------------------------------------------------------------------

describe("ContextScanProgress", () => {
  const baseJob: ContextScanJob = {
    id: "scan-1",
    status: "processing",
    progress: 60,
    message: "drafting-voice",
    tokens_used: 0,
  };

  it("renders the progress percentage and milestone steps", () => {
    render(<ContextScanProgress job={baseJob} />);
    expect(screen.getByTestId("context-scan-progress")).toBeInTheDocument();
    expect(screen.getByText("60%")).toBeInTheDocument();
    expect(screen.getByText("Drafting your voice profile")).toBeInTheDocument();
  });

  it("renders the error and retry action on failure", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    render(
      <ContextScanProgress
        job={{ ...baseJob, status: "failed", error: "corpus was empty" }}
        onRetry={onRetry}
      />,
    );
    expect(screen.getByText("corpus was empty")).toBeInTheDocument();
    await user.click(screen.getByText("Try again"));
    expect(onRetry).toHaveBeenCalled();
  });
});

// ---------------------------------------------------------------------------
// ContextScanReview
// ---------------------------------------------------------------------------

describe("ContextScanReview", () => {
  function reviewAdapter(projects: unknown[] = [{ id: "p1", name: "Existing" }]): {
    adapter: MockAdapter;
    approveContextScan: ReturnType<typeof vi.fn>;
  } {
    const adapter = createMockAdapter();
    const created: VoiceProfile = {
      ...sampleScanProfile,
      id: "prof-created",
      name: "Edited Voice",
    };
    const approveContextScan = vi.fn().mockResolvedValue({
      profile: created,
      profile_action: "created",
      concepts_created: 2,
      concepts_existing: 0,
      concept_ids: ["c1", "c2"],
    });
    adapter.approveContextScan = approveContextScan;
    (adapter as unknown as Record<string, unknown>).listProjects = vi
      .fn()
      .mockResolvedValue(projects);
    return { adapter, approveContextScan };
  }

  it("renders per-field confidence badges with source attribution", () => {
    const { adapter } = reviewAdapter();
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={vi.fn()} />,
      adapter,
    );

    const badges = screen.getAllByTestId("context-scan-field-confidence");
    // tone, style, examples
    expect(badges).toHaveLength(3);
    expect(screen.getByText("82% confidence")).toBeInTheDocument();
    expect(screen.getByText("Consistent register across brand-guide.docx")).toBeInTheDocument();
    // Provenance lists every corpus source.
    expect(screen.getByText("https://acme.example/about")).toBeInTheDocument();
  });

  it("approves with the edited draft and only the selected terms", async () => {
    const user = userEvent.setup();
    const { adapter, approveContextScan } = reviewAdapter();
    const onApproved = vi.fn();
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={onApproved} />,
      adapter,
    );

    // Refine: rename the profile before approving.
    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Edited Voice");

    // Deselect the second candidate term ("stream").
    const rows = screen.getAllByTestId("context-scan-term-row");
    expect(rows).toHaveLength(3);
    await user.click(screen.getByLabelText("Include stream"));

    await user.click(screen.getByTestId("context-scan-approve"));

    await waitFor(() => expect(onApproved).toHaveBeenCalledTimes(1));
    expect(approveContextScan).toHaveBeenCalledTimes(1);
    const [ws, scanId, request] = approveContextScan.mock.calls[0];
    expect(ws).toBe("demo");
    expect(scanId).toBe("scan-1");
    expect(request.profile.name).toBe("Edited Voice");
    expect(request.profile).not.toHaveProperty("vocabulary");

    // Only the still-selected terms are approved.
    const approvedTerms = (request.terms as { term: string }[]).map((t) => t.term);
    expect(approvedTerms).toEqual(["workspace", "convergence"]);

    // Navigation target receives the created profile.
    expect(onApproved).toHaveBeenCalledWith(expect.objectContaining({ id: "prof-created" }));
  });

  it("says before and after that the profile and the terms are suggestions", async () => {
    const user = userEvent.setup();
    const { adapter, approveContextScan } = reviewAdapter();
    adapter.getWorkspacePermissions = async () => ({
      permissions: [],
      languages: [],
      suggests_voices: true,
    });
    approveContextScan.mockResolvedValue({
      profile: null,
      profile_action: "suggested",
      concepts_created: 0,
      concepts_suggested: 3,
      concepts_existing: 0,
      concept_ids: [],
    });
    const onApproved = vi.fn();
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={onApproved} />,
      adapter,
    );
    expect(await screen.findByText(/Your change is a suggestion/)).toHaveTextContent(
      "A member who manages voice profiles in the whole workspace decides it.",
    );
    await user.click(screen.getByRole("button", { name: "Suggest the profile" }));
    const said = await screen.findByRole("status");
    expect(said).toHaveTextContent("The voice is a suggestion now.");
    expect(said).toHaveTextContent("The terms are suggestions now.");
    expect(onApproved).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(onApproved).toHaveBeenCalledWith(null);
  });

  it("says that approving creates the first project in an empty workspace", async () => {
    const { adapter } = reviewAdapter([]);
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={vi.fn()} />,
      adapter,
    );
    expect(await screen.findByTestId("context-scan-first-project")).toBeInTheDocument();
  });

  it("says nothing about a project when the workspace has one", async () => {
    const { adapter } = reviewAdapter();
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={vi.fn()} />,
      adapter,
    );
    await waitFor(() => expect(adapter.listProjects).toHaveBeenCalled());
    expect(screen.queryByTestId("context-scan-first-project")).not.toBeInTheDocument();
  });

  it("disables approve when the name is cleared", async () => {
    const user = userEvent.setup();
    const { adapter } = reviewAdapter();
    renderWithProviders(
      <ContextScanReview scanId="scan-1" draft={sampleContextScanDraft} onApproved={vi.fn()} />,
      adapter,
    );
    await user.clear(screen.getByLabelText("Name"));
    expect(screen.getByTestId("context-scan-approve")).toBeDisabled();
  });
});

// ---------------------------------------------------------------------------
// ContextScanLiveTester
// ---------------------------------------------------------------------------

describe("ContextScanLiveTester", () => {
  it("debounces checkVoiceDraft and renders score + findings", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    renderWithProviders(
      <ContextScanLiveTester profile={sampleScanProfile} debounceMs={50} />,
      adapter,
    );

    const tester = screen.getByTestId("context-scan-live-tester");
    const textarea = tester.querySelector("textarea");
    expect(textarea).not.toBeNull();

    // Many keystrokes in quick succession must collapse into one check.
    await user.type(textarea!, "our synergy story");
    await waitFor(() => expect(adapter.checkVoiceDraftCalls).toHaveLength(1));
    // Give the debounce window time to prove no further calls fire.
    await new Promise((r) => setTimeout(r, 120));
    expect(adapter.checkVoiceDraftCalls).toHaveLength(1);
    expect(adapter.checkVoiceDraftCalls[0].text).toBe("our synergy story");

    // The deterministic mock flags the forbidden term.
    expect(await screen.findByText("62")).toBeInTheDocument();
    expect(screen.getByText('Uses the term "synergy"')).toBeInTheDocument();
    // The mock delivers the SERVER finding shape (core/check.Finding's
    // `category`); the tester must normalize it to the UI's `dimension` —
    // regression lock for the review-page crash on the first live check.
    expect(screen.getByText("vocabulary")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// ContextScanAxes
// ---------------------------------------------------------------------------

describe("ContextScanAxes", () => {
  const axes = sampleContextScanDraft.axes ?? [];
  const structural = axes.find((a) => a.axis === "product")!;
  const declared = axes.find((a) => a.axis === "audience")!;

  it("keeps a structural axis unapprovable until a collection is named", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    renderWithProviders(<ContextScanAxes axes={[structural]} />, adapter);

    const propose = screen.getByRole("button", { name: /propose in kapi\.yaml/i });
    expect(propose).toBeDisabled();

    await user.click(screen.getByLabelText("Project for product"));
    await user.click(await screen.findByRole("option", { name: sampleProject.name }));
    expect(propose).toBeDisabled();

    await user.click(screen.getByLabelText("Collection for product"));
    await user.click(await screen.findByRole("option", { name: sampleCollection.name }));
    await waitFor(() => expect(propose).toBeEnabled());

    await user.click(propose);
    await waitFor(() =>
      expect(adapter.approveAxisCalls).toEqual([
        { axis: "product", value: structural.values[0], collection: sampleCollection.name },
      ]),
    );
    expect(await screen.findByText(/collections\.docs\.channel/)).toBeInTheDocument();
  });

  it("asks a declared axis for a project only, and never a collection", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    renderWithProviders(<ContextScanAxes axes={[declared]} />, adapter);

    expect(screen.queryByLabelText("Collection for audience")).not.toBeInTheDocument();

    await user.click(screen.getByLabelText("Project for audience"));
    await user.click(await screen.findByRole("option", { name: sampleProject.name }));

    const propose = screen.getByRole("button", { name: /propose in kapi\.yaml/i });
    await waitFor(() => expect(propose).toBeEnabled());
    await user.click(propose);

    await waitFor(() =>
      expect(adapter.approveAxisCalls).toEqual([{ axis: "audience", value: declared.values[0] }]),
    );
    expect(await screen.findByText(/defaults\.coordinates\.audience/)).toBeInTheDocument();
  });

  it("approves the value the reviewer picked, not the first one", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    renderWithProviders(<ContextScanAxes axes={[declared]} />, adapter);

    await user.click(screen.getByRole("button", { name: declared.values[1] }));
    await user.click(screen.getByLabelText("Project for audience"));
    await user.click(await screen.findByRole("option", { name: sampleProject.name }));
    await user.click(screen.getByRole("button", { name: /propose in kapi\.yaml/i }));

    await waitFor(() =>
      expect(adapter.approveAxisCalls).toEqual([{ axis: "audience", value: declared.values[1] }]),
    );
  });

  // The server's refusals name what to do next. Summarising them would cost the
  // reviewer the only instruction they get.
  it("shows the server's refusal verbatim", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter();
    adapter.approveAxis = vi
      .fn()
      .mockRejectedValue(new Error("this collection has no product yet"));
    renderWithProviders(<ContextScanAxes axes={[declared]} />, adapter);

    await user.click(screen.getByLabelText("Project for audience"));
    await user.click(await screen.findByRole("option", { name: sampleProject.name }));
    await user.click(screen.getByRole("button", { name: /propose in kapi\.yaml/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "this collection has no product yet",
    );
  });

  it("renders nothing when the scan proposed no axes", () => {
    const adapter = createMockAdapter();
    renderWithProviders(<ContextScanAxes axes={[]} />, adapter);
    expect(screen.queryByTestId("context-scan-axes")).not.toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// Poll cadence
// ---------------------------------------------------------------------------

describe("contextScanPollInterval", () => {
  it("polls while queued or processing and stops on terminal states", () => {
    expect(contextScanPollInterval(undefined)).toBe(1500);
    expect(contextScanPollInterval("queued")).toBe(1500);
    expect(contextScanPollInterval("processing")).toBe(1500);
    expect(contextScanPollInterval("completed")).toBe(false);
    expect(contextScanPollInterval("failed")).toBe(false);
  });
});
