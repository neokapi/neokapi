import { describe, expect, it, vi } from "vite-plus/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ServerReviewPlan } from "@neokapi/bowrain-client";
import { ApiProvider, WorkspaceProvider, type ApiAdapter, type PermissionName } from "@neokapi/ui";
import { ReviewPlanButton, ReviewPlanPanel } from "./review-plan-panel";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children?: React.ReactNode }) => <a>{children}</a>,
}));

const plan: ServerReviewPlan = {
  stream: "main",
  involvement: "context",
  next: "coordinates",
  coordinates: { source_language: "en", confirmed: false },
  context: { waiting: 0, concepts: 0 },
  exceptions: {},
  languages: [{ locale: "fr", waiting: 1, failing: 0, pages: 0, settleable: 1 }],
};

function setup(
  permissions: PermissionName[],
  stream = "main",
  served: ServerReviewPlan = plan,
  Plan = ReviewPlanPanel as typeof ReviewPlanButton,
) {
  const queries = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const api = {
    getCallerPermissions: vi.fn().mockResolvedValue({ permissions, languages: [] }),
    getReviewPlan: vi.fn().mockResolvedValue(served),
    getKnownLocales: vi.fn().mockResolvedValue([]),
    confirmReviewCoordinates: vi.fn().mockResolvedValue(undefined),
    setReviewInvolvement: vi.fn().mockResolvedValue(undefined),
    settleReviewPlan: vi.fn().mockResolvedValue({ approved: 1, first_pass: true }),
    startReviewPlanScan: vi.fn().mockResolvedValue(undefined),
    runProjectChecks: vi.fn().mockResolvedValue({ job_id: "job-1" }),
    getJob: vi.fn().mockResolvedValue({ id: "job-1", status: "completed" }),
  };
  render(
    <QueryClientProvider client={queries}>
      <ApiProvider adapter={api as unknown as ApiAdapter}>
        <WorkspaceProvider
          initialWorkspace={{
            id: "acme",
            slug: "acme",
            name: "Acme",
            description: "",
            logo_url: "",
            type: "team",
            role: "member",
          }}
        >
          <Plan ws="acme" projectId="p1" stream={stream} />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { queries, api };
}

/** A plan whose every count is n. */
const counting = (n: number): ServerReviewPlan => ({
  ...plan,
  next: "context",
  held: "context",
  coordinates: { source_language: "en", target_languages: ["de", "nb"], confirmed: true },
  context: { waiting: n, concepts: n, untranslated: { de: n } },
  exceptions: {
    source_findings: n,
    by_rule: { targets: { de: [{ key: "sign-in", rule: "Say sign in", count: n }] } },
  },
  languages: [
    { locale: "de", waiting: n, failing: n, pages: n, pages_total: n, settleable: n, held: n },
  ],
  policy: { settle: "held", context_open: n },
});

/** Opens a step of the plan and gives its line and content. */
async function openStep(title: string) {
  const line = await screen.findByRole("button", { name: new RegExp(title) });
  if (line.getAttribute("aria-expanded") !== "true") fireEvent.click(line);
  return line.closest("li")!;
}

describe("the review plan", () => {
  it("opens the next step alone, with one main button and no explanation", async () => {
    setup(["manage_project", "review", "manage_voice"]);
    const panel = await screen.findByTestId("review-plan");
    const open = within(panel).getAllByRole("button", { expanded: true });
    expect(open).toHaveLength(1);
    expect(open[0]).toHaveAccessibleName(/Where context applies/);
    expect(within(panel).getAllByRole("button", { expanded: false })).toHaveLength(4);
    expect(within(panel).getByRole("button", { name: "Confirm" })).toBeEnabled();
    expect(panel.querySelectorAll('[data-variant="default"]')).toHaveLength(1);
    // A line has at most a few words. Nothing on the panel is a paragraph.
    for (const text of panel.querySelectorAll("p, li, dd, span"))
      if (text.childElementCount === 0) expect(text.textContent!.split(" ").length).toBeLessThan(9);
  });

  it("moves on to the next step when one is done", async () => {
    const { api } = setup(["manage_project"]);
    api.getReviewPlan.mockResolvedValue({ ...plan, next: "context", context: { waiting: 5 } });
    fireEvent.click(await screen.findByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { expanded: true })).toHaveAccessibleName(/5 to decide/),
    );
    expect(screen.getByText("Review suggestions")).toBeVisible();
  });

  it("shows a read-only plan to a viewer", async () => {
    setup(["view_content"]);
    const pages = await openStep("Pages to read");
    expect(within(pages).getByRole("combobox")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Confirm" })).toBeNull();
    for (const button of screen.getAllByRole("button"))
      expect(button).toHaveAttribute("aria-expanded");
  });

  it("opens beside the queue, and closes when a step leads to the queue", async () => {
    setup(["view_content"], "main", counting(2), ReviewPlanButton);
    expect(screen.queryByTestId("review-plan")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Review plan" }));
    const sheet = await screen.findByRole("dialog", { name: "Review plan" });
    expect(await within(sheet).findByTestId("review-plan")).toBeVisible();
    await openStep("Pages to read");
    fireEvent.click(within(sheet).getByText("Read the pages"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows a refused update and reloads the project after a successful retry", async () => {
    const { api, queries } = setup(["manage_project"]);
    queries.setQueryData(["project", "acme", "p1", "draft"], {});
    api.confirmReviewCoordinates.mockRejectedValueOnce(new Error("Coordinates changed"));
    const confirm = await screen.findByRole("button", { name: "Confirm" });
    expect(screen.getByText("Where context applies")).toBeVisible();
    fireEvent.click(confirm);
    expect(await screen.findByRole("alert")).toHaveTextContent("Coordinates changed");
    fireEvent.click(confirm);
    await waitFor(() => expect(api.getReviewPlan).toHaveBeenCalledTimes(2));
    expect(queries.getQueryState(["project", "acme", "p1", "draft"])?.isInvalidated).toBe(true);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("offers project settings on another stream and keeps main coordinate confirmation on main", async () => {
    setup(["manage_project", "review"], "draft");
    const pages = await openStep("Pages to read");
    await waitFor(() => expect(within(pages).getByRole("combobox")).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Confirm" })).toBeNull();
    await openStep("Terms and rules");
    expect(screen.queryByRole("button", { name: "Scan again" })).toBeNull();
    await openStep("Approve the rest");
    expect(screen.getByRole("button", { name: "Approve the translation" })).toBeEnabled();
  });

  it("checks the source text for a reviewer, and reads the plan again", async () => {
    const { api } = setup(["review"]);
    await openStep("Failed checks");
    fireEvent.click(await screen.findByRole("button", { name: "Check the original" }));
    await waitFor(() => expect(api.getReviewPlan).toHaveBeenCalledTimes(2));
    expect(api.runProjectChecks).toHaveBeenCalledWith("acme", "p1", "main");
    expect(api.getJob).toHaveBeenCalledWith("acme", "job-1");
  });

  it("says why the source text was not checked", async () => {
    const { api } = setup(["review"]);
    api.getJob.mockResolvedValue({ id: "job-1", status: "failed", error: "The check stopped." });
    await openStep("Failed checks");
    fireEvent.click(await screen.findByRole("button", { name: "Check the original" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The check stopped.");
    expect(screen.getByRole("button", { name: "Check the original" })).toBeEnabled();
  });

  it("follows a check that started by itself, and then offers another one", async () => {
    const running = { ...plan, exceptions: { checking: true } };
    const { api } = setup(["review"], "main", running);
    await openStep("Failed checks");
    const button = await screen.findByRole("button", { name: "Checking…" });
    expect(button).toBeDisabled();
    const panel = screen.getByTestId("review-plan");
    expect(panel).not.toHaveTextContent("Not checked yet");
    api.getReviewPlan.mockResolvedValue({ ...plan, exceptions: { source_findings: 3 } });
    expect(
      await screen.findByRole("button", { name: "Check again" }, { timeout: 5000 }),
    ).toBeEnabled();
    expect(panel).toHaveTextContent("3 to fix");
    expect(api.runProjectChecks).not.toHaveBeenCalled();
  });

  it("tells a viewer that the check runs", async () => {
    setup(["view_content"], "main", { ...plan, exceptions: { checking: true } });
    const step = await openStep("Failed checks");
    expect(step).toHaveTextContent("Checking…");
    expect(within(step).getAllByRole("button")).toHaveLength(1);
  });

  it("shows why term proposals stopped on the workspace's own AI provider", async () => {
    const job = {
      id: "job-1",
      status: "failed",
      progress: 0,
      created_at: "2026-11-20T00:00:00Z",
      updated_at: "2026-11-20T00:01:00Z",
    };
    const reason = "The AI provider configured for this workspace rejected the request.";
    const served = counting(2);
    setup(["view_content"], "main", {
      ...served,
      context: { ...served.context, proposals: { ...job, error: reason } },
    });
    const shown = await screen.findByTestId("plan-proposals-error");
    expect(shown).toHaveTextContent("Term proposals stopped.");
    expect(shown).toHaveTextContent(reason);
    expect(shown).toHaveTextContent("Term proposals start again with the next push.");
  });

  it("shows why the scan for terms stopped on the workspace's own AI provider", async () => {
    const job = {
      id: "job-1",
      status: "failed",
      progress: 0,
      created_at: "2026-11-20T00:00:00Z",
      updated_at: "2026-11-20T00:01:00Z",
    };
    const reason = "The AI provider configured for this workspace rejected the request.";
    const served = counting(2);
    setup(["view_content"], "main", {
      ...served,
      context: { ...served.context, scan: { ...job, error: reason } },
    });
    const shown = await screen.findByTestId("plan-scan-error");
    expect(shown).toHaveTextContent("The scan for terms stopped.");
    expect(shown).toHaveTextContent(reason);
    expect(screen.queryByText(/The last scan failed/)).toBeNull();
  });

  it("shows no reason for any other failed proposal job", async () => {
    const served = counting(2);
    setup(["view_content"], "main", {
      ...served,
      context: {
        ...served.context,
        proposals: {
          id: "job-1",
          status: "failed",
          progress: 0,
          created_at: "2026-11-20T00:00:00Z",
          updated_at: "2026-11-20T00:01:00Z",
        },
      },
    });
    expect(await screen.findByTestId("review-plan")).toBeVisible();
    expect(screen.queryByTestId("plan-proposals-error")).toBeNull();
  });

  it.each([
    [1, "1 to decide", "1 to fix", "1 after step 2"],
    [1200, "1,200 to decide", "2,400 to fix", "1,200 after step 2"],
  ])("shows what waits at each step as one short fact, for %i", async (n, decide, fix, waits) => {
    const served = counting(n);
    setup(["view_content"], "main", {
      ...served,
      exceptions: { ...served.exceptions, source_findings: fix === "1 to fix" ? 0 : n },
    });
    expect(await openStep("Terms and rules")).toHaveTextContent(decide);
    expect(screen.getByTestId("plan-untranslated")).toHaveTextContent("Missing in German");
    const failed = await openStep("Failed checks");
    expect(failed).toHaveTextContent(fix);
    expect(failed).toHaveTextContent("Say sign in");
    expect(await openStep("Where context applies")).toHaveTextContent(
      "English, German, Norwegian Bokm\u00e5l",
    );
    expect(screen.getByTestId("step-policy")).toHaveTextContent(waits);
  });

  it("shows no count of nothing", async () => {
    const served = counting(0);
    setup(["view_content"], "main", { ...served, next: "", held: undefined });
    const panel = await screen.findByTestId("review-plan");
    expect(within(panel).getAllByRole("img", { name: "Done" })).toHaveLength(5);
    expect(panel.querySelector('[data-slot="step-fact"]')).toBeNull();
  });

  it("leaves out the step of the checks where a person reads every translation", async () => {
    const served = counting(3);
    setup(["manage_project"], "main", {
      ...served,
      involvement: "every",
      policy: { settle: "none", context_open: 0 },
    });
    expect(await openStep("Pages to read")).toHaveTextContent("Every translation");
    expect(screen.queryByTestId("step-policy")).toBeNull();
  });
});
