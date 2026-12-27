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
    by_rule: { targets: { de: [{ rule: "Say sign in", count: n }] } },
  },
  languages: [
    { locale: "de", waiting: n, failing: n, pages: n, pages_total: n, settleable: n, held: n },
  ],
  policy: { settle: "held", context_open: n },
});

describe("the review plan", () => {
  it("shows a read-only plan to a viewer", async () => {
    setup(["view_content"]);
    expect(await screen.findByRole("combobox")).toBeDisabled();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("opens beside the queue, and closes when a step leads to the queue", async () => {
    setup(["view_content"], "main", counting(2), ReviewPlanButton);
    expect(screen.queryByTestId("review-plan")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Review plan" }));
    const sheet = await screen.findByRole("dialog", { name: "Review plan" });
    expect(await within(sheet).findByTestId("review-plan")).toBeVisible();
    fireEvent.click(within(sheet).getByText("Read the pages"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows a refused update and reloads the project after a successful retry", async () => {
    const { api, queries } = setup(["manage_project"]);
    queries.setQueryData(["project", "acme", "p1", "draft"], {});
    api.confirmReviewCoordinates.mockRejectedValueOnce(new Error("Coordinates changed"));
    const confirm = await screen.findByRole("button", { name: "Confirm" });
    expect(screen.getByText("Where context applies")).toBeVisible();
    expect(screen.getByTestId("plan-coordinates-lead")).toHaveTextContent(
      "Check which products, channels and languages your content belongs to.",
    );
    fireEvent.click(confirm);
    expect(await screen.findByRole("alert")).toHaveTextContent("Coordinates changed");
    fireEvent.click(confirm);
    await waitFor(() => expect(api.getReviewPlan).toHaveBeenCalledTimes(2));
    expect(queries.getQueryState(["project", "acme", "p1", "draft"])?.isInvalidated).toBe(true);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("offers project settings on another stream and keeps main coordinate confirmation on main", async () => {
    setup(["manage_project", "review"], "draft");
    await waitFor(() => expect(screen.getByRole("combobox")).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Confirm" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Scan again" })).toBeNull();
    expect(screen.getByRole("button", { name: "Approve the translation" })).toBeEnabled();
  });

  it("checks the source text for a reviewer, and reads the plan again", async () => {
    const { api } = setup(["review"]);
    fireEvent.click(await screen.findByRole("button", { name: "Check the source text" }));
    await waitFor(() => expect(api.getReviewPlan).toHaveBeenCalledTimes(2));
    expect(api.runProjectChecks).toHaveBeenCalledWith("acme", "p1", "main");
    expect(api.getJob).toHaveBeenCalledWith("acme", "job-1");
  });

  it("says why the source text was not checked", async () => {
    const { api } = setup(["review"]);
    api.getJob.mockResolvedValue({ id: "job-1", status: "failed", error: "The check stopped." });
    fireEvent.click(await screen.findByRole("button", { name: "Check the source text" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The check stopped.");
    expect(screen.getByRole("button", { name: "Check the source text" })).toBeEnabled();
  });

  it("follows a check that started by itself, and then offers another one", async () => {
    const running = { ...plan, exceptions: { checking: true } };
    const { api } = setup(["review"], "main", running);
    const button = await screen.findByRole("button", { name: "Checking the source text…" });
    expect(button).toBeDisabled();
    const panel = screen.getByTestId("review-plan");
    expect(panel).not.toHaveTextContent("The source has not been checked yet");
    api.getReviewPlan.mockResolvedValue({ ...plan, exceptions: { source_findings: 3 } });
    expect(
      await screen.findByRole("button", { name: "Check again" }, { timeout: 5000 }),
    ).toBeEnabled();
    expect(panel).toHaveTextContent("3 findings in the source");
    expect(api.runProjectChecks).not.toHaveBeenCalled();
  });

  it("tells a viewer that the check runs", async () => {
    setup(["view_content"], "main", { ...plan, exceptions: { checking: true } });
    expect(await screen.findByText("Checking the source text…")).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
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

  it("writes one of a thing in the singular, and names each language", async () => {
    setup(["view_content"], "main", counting(1));
    const panel = await screen.findByTestId("review-plan");
    for (const sentence of [
      "English into German, Norwegian Bokm\u00e5l",
      "1 term or voice rule to decide \u00b7 1 term in the source language",
      "1 term has no German term yet",
      "1 finding in the source \u00b7 1 translation fails a check",
      "German, by rule",
      "Read 1 of 1 page: one in ten from each channel",
      "1 translation clears every check.",
      "The approval waits until the context is decided: 1 decision is still open.",
      "1 German translation waits until the context is decided.",
    ])
      expect(panel).toHaveTextContent(sentence);
  });

  it("writes many in the plural, with the count grouped", async () => {
    setup(["view_content"], "main", counting(1200));
    const panel = await screen.findByTestId("review-plan");
    for (const sentence of [
      "1,200 terms and voice rules to decide \u00b7 1,200 terms in the source language",
      "1,200 terms have no German term yet",
      "1,200 findings in the source \u00b7 1,200 translations fail a check",
      "Read 1,200 of 1,200 pages: one in ten from each channel",
      "1,200 translations clear every check.",
      "The approval waits until the context is decided: 1,200 decisions are still open.",
      "1,200 German translations wait until the context is decided.",
    ])
      expect(panel).toHaveTextContent(sentence);
  });
});
