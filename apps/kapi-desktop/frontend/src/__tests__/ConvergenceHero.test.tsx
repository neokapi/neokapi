import { render, screen, waitFor, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { ConvergenceHero, ConvergePlanDialog } from "../components/ConvergenceHero";
import { api } from "../hooks/useApi";
import { useProjectStoreSync } from "../hooks/useProjectStoreSync";
import { createQueryClient } from "../lib/queryClient";
import type { ConvergePlan, ConvergenceReport } from "../types/api";

const driftedPlan: ConvergePlan = {
  plan: {
    flow: "translate",
    scopes: [
      {
        locale: "fr-FR",
        collection: "docs",
        missing_target: 12,
        memory_exact: 4,
        ai_remaining: 8,
        to_translate: 12,
        token_estimate: 640,
      },
      {
        locale: "de-DE",
        collection: "docs",
        missing_target: 9,
        memory_exact: 0,
        drafts: 5,
        ai_remaining: 4,
        to_translate: 9,
        token_estimate: 320,
      },
    ],
    totals: {
      missing_target: 21,
      memory_exact: 4,
      drafts: 5,
      ai_remaining: 12,
      to_translate: 21,
      token_estimate: 960,
    },
    note: "Content-memory leverage counts exact-hash hits only. The token estimate is approximate. It counts the instructions, the voice, the blocks and the translations of the AI requests. It leaves out the tokens a model uses to reason.",
  },
  changedFiles: 0,
  removedFiles: 0,
  storeMissing: false,
  versionStale: false,
};

const driftedReport: ConvergenceReport = {
  locales: [
    {
      locale: "fr-FR",
      collection: "docs",
      total: 40,
      pct: { translated: 70 },
      gated: true,
      shippable: false,
      pending: [{ state: "translated", actual: 70, required: 100 }],
      failing_checks: 2,
    },
  ],
  review: [
    { locale: "fr-FR", file: "docs/a.md", key: "k1", source: "Hello" },
    { locale: "fr-FR", file: "docs/a.md", key: "k2", source: "World" },
  ],
};

const convergedPlan: ConvergePlan = {
  plan: {
    flow: "translate",
    scopes: null,
    totals: {
      missing_target: 0,
      memory_exact: 0,
      ai_remaining: 0,
      to_translate: 0,
      token_estimate: 0,
    },
    note: "Content-memory leverage counts exact-hash hits only. The token estimate is approximate. It counts the instructions, the voice, the blocks and the translations of the AI requests. It leaves out the tokens a model uses to reason.",
  },
  changedFiles: 0,
  removedFiles: 0,
  storeMissing: false,
  versionStale: false,
};

const convergedReport: ConvergenceReport = {
  locales: [
    {
      locale: "fr-FR",
      collection: "docs",
      total: 40,
      pct: { translated: 100, established: 100 },
      gated: true,
      shippable: true,
    },
  ],
  review: [],
};

describe("ConvergenceHero", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("counts the work by who does it, and leads each count to its place", async () => {
    const onOpenReview = vi.fn();
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        onOpenReview={onOpenReview}
        convergence={driftedReport}
        plan={driftedPlan}
        lastRunError={null}
      />,
    );
    expect(screen.getByText("Translations are missing")).toBeInTheDocument();
    const counts = document.querySelector('[data-slot="hero-counts"]') as HTMLElement;
    expect(counts).toHaveTextContent("21blocks to translate");
    expect(counts).toHaveTextContent("2waiting for review");
    expect(counts).toHaveTextContent("1language not shipping yet");

    await userEvent.click(within(counts).getByRole("button", { name: /waiting for review/ }));
    expect(onOpenReview).toHaveBeenCalledTimes(1);

    // The run's action names its work and its size.
    const btn = screen.getByRole("button", { name: "Translate 21 blocks" });
    expect(btn).toBeEnabled();
    expect(document.querySelector('[data-slot="hero-run-size"]')).toBeInTheDocument();
  });

  it("lists what holds each language back, and leads to Checks", async () => {
    const onOpenChecks = vi.fn();
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        onOpenReview={vi.fn()}
        onOpenChecks={onOpenChecks}
        convergence={driftedReport}
        plan={driftedPlan}
        lastRunError={null}
      />,
    );
    const counts = document.querySelector('[data-slot="hero-counts"]') as HTMLElement;
    await userEvent.click(
      within(counts).getByRole("button", { name: /language not shipping yet/ }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("70% translated; the ship gate needs 100%");
    expect(dialog).toHaveTextContent("2 failing a check");
    await userEvent.click(within(dialog).getByRole("button", { name: "Open checks" }));
    expect(onOpenChecks).toHaveBeenCalledTimes(1);
  });

  it("reads the files itself instead of asking for an extract", () => {
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={driftedReport}
        plan={{ ...driftedPlan, storeMissing: true, changedFiles: 3 }}
        lastRunError={null}
      />,
    );
    const hero = document.querySelector('[data-slot="convergence-hero"]') as HTMLElement;
    expect(screen.getByText("Reading the project's files…")).toBeInTheDocument();
    expect(hero.textContent).not.toMatch(/extract/i);
    expect(document.querySelector('[data-slot="hero-counts"]')).toBeNull();
  });

  it("names a failed read of the files", async () => {
    vi.spyOn(api, "syncProjectStore").mockRejectedValue(
      new Error("read the project's files: open web/en/a.md: permission denied"),
    );
    function Synced() {
      useProjectStoreSync("t1");
      return (
        <ConvergenceHero
          tabID="t1"
          onBringUpToDate={vi.fn()}
          convergence={driftedReport}
          plan={{ ...driftedPlan, storeMissing: true }}
          lastRunError={null}
        />
      );
    }
    render(<Synced />);
    await waitFor(() =>
      expect(document.querySelector('[data-slot="hero-sync-error"]')).not.toBeNull(),
    );
    expect(screen.getByText("Could not read the project's files")).toBeInTheDocument();
    expect(screen.queryByText("Reading the project's files…")).not.toBeInTheDocument();
  });

  it("launches the run from the primary button, then navigates to the runner", async () => {
    const onBringUpToDate = vi.fn();
    const bringUpToDate = vi.spyOn(api, "bringUpToDate").mockResolvedValue(null);
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={onBringUpToDate}
        convergence={driftedReport}
        plan={driftedPlan}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /^Translate \d+ blocks?$/ }));
    // The hero itself owns the launch; navigation happens only after success.
    await waitFor(() => expect(onBringUpToDate).toHaveBeenCalledTimes(1));
    expect(bringUpToDate).toHaveBeenCalledWith("t1");
  });

  it("surfaces a synchronous launch error inline and stays home", async () => {
    const onBringUpToDate = vi.fn();
    vi.spyOn(api, "bringUpToDate").mockRejectedValue(
      new Error("no target languages configured (defaults.target_languages)"),
    );
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={onBringUpToDate}
        convergence={driftedReport}
        plan={driftedPlan}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /^Translate \d+ blocks?$/ }));

    // The error renders inline on the hero…
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("no target languages configured");
    // …and the user never navigates to a dead runner view.
    expect(onBringUpToDate).not.toHaveBeenCalled();
  });

  it("renders the quiet reopen state when the project files are missing", async () => {
    vi.spyOn(api, "getConvergence").mockRejectedValue(
      new Error("project files are missing or moved — reopen the project"),
    );
    vi.spyOn(api, "getConvergePlan").mockRejectedValue(
      new Error("project files are missing or moved — reopen the project"),
    );
    render(<ConvergenceHero tabID="t1" onBringUpToDate={vi.fn()} />);

    expect(await screen.findByText("Project files are missing or moved")).toBeInTheDocument();
    // Quiet terminal state: no run controls, no error banner.
    expect(document.querySelector('[data-slot="hero-bring-up-to-date"]')).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("reads the numbers again when the page opens after a run", async () => {
    vi.spyOn(api, "getConvergence").mockResolvedValue(driftedReport);
    vi.spyOn(api, "getProjectServer").mockResolvedValue(null);
    vi.spyOn(api, "getProjectLastRunError").mockResolvedValue(null);
    const plan = vi.spyOn(api, "getConvergePlan").mockResolvedValue(driftedPlan);
    // The app keeps one cache while the person moves between the pages.
    const client = createQueryClient();
    const page = (open: boolean) => (
      <QueryClientProvider client={client}>
        {open && <ConvergenceHero tabID="t1" onBringUpToDate={vi.fn()} />}
      </QueryClientProvider>
    );
    const { rerender } = render(page(true));
    expect(await screen.findByRole("button", { name: "Translate 21 blocks" })).toBeInTheDocument();

    rerender(page(false));
    plan.mockResolvedValue(convergedPlan);
    rerender(page(true));

    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /^Translate/ })).not.toBeInTheDocument(),
    );
    expect(plan).toHaveBeenCalledTimes(2);
  });

  it("renders the calm state with no run action when converged", () => {
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={convergedReport}
        plan={convergedPlan}
      />,
    );
    expect(screen.getByText("Up to date · all gates green")).toBeInTheDocument();
    expect(document.querySelector('[data-slot="hero-bring-up-to-date"]')).not.toBeInTheDocument();
  });

  it("shows where the translations of the next run come from, on one line", () => {
    const plan: ConvergePlan = {
      ...driftedPlan,
      plan: {
        ...driftedPlan.plan!,
        totals: {
          missing_target: 26,
          unanswered: 2,
          memory_exact: 5,
          ai_remaining: 23,
          to_translate: 28,
          token_estimate: 241,
        },
      },
      recycled: { blocks: 91, at: "2026-11-12T09:00:00Z" },
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={driftedReport}
        plan={plan}
        lastRunError={null}
      />,
    );
    expect(document.querySelector('[data-slot="hero-run-size"]')).toHaveTextContent(
      "Next run: 5 recycled, 23 by the AI model (about 240 tokens)",
    );
    expect(screen.getByRole("button", { name: "Translate 28 blocks" })).toBeEnabled();
    // What the app added by itself is under "What changed" on Home.
    expect(screen.queryByText(/91/)).not.toBeInTheDocument();
  });

  it("offers no run for translations that are ready and wait for a person", async () => {
    const report: ConvergenceReport = {
      ...driftedReport,
      locales: [
        {
          locale: "nl",
          collection: "app",
          total: 38,
          gated: true,
          shippable: false,
          pct: { draft: 50, translated: 50, established: 0 },
          pending: [
            { state: "translated", actual: 50, required: 100 },
            { state: "established", actual: 0, required: 50 },
          ],
        },
      ],
    };
    const nl = {
      missing_target: 18,
      unanswered: 1,
      memory_exact: 0,
      ai_remaining: 0,
      held: 19,
      held_unlisted: 19,
      to_translate: 0,
      token_estimate: 0,
    };
    const plan: ConvergePlan = {
      ...driftedPlan,
      plan: {
        ...driftedPlan.plan!,
        scopes: [{ locale: "nl", collection: "app", ...nl }],
        totals: nl,
      },
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={report}
        plan={plan}
        lastRunError={null}
      />,
    );
    expect(screen.getByText("Waiting for a person")).toBeInTheDocument();
    expect(document.querySelector('[data-slot="hero-counts"]')).toHaveTextContent(
      "0blocks to translate",
    );
    expect(document.querySelector('[data-slot="hero-held"]')).toHaveTextContent(
      "19 translations are ready, but not in the language files yet",
    );
    expect(document.querySelector('[data-slot="hero-run-size"]')).not.toBeInTheDocument();
    expect(document.querySelector('[data-slot="hero-bring-up-to-date"]')).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /Plan/ }));
    expect(document.querySelector('[data-slot="plan-totals"]')).toHaveTextContent("Total0000190");
    expect(document.querySelector('[data-slot="plan-held-unlisted"]')).toHaveTextContent(
      "Review does not show 19 of them yet.",
    );
    expect(document.querySelector('[data-slot="plan-confirm"]')).not.toBeInTheDocument();
  });

  it("asks for a target folder instead of claiming up to date when no collection has one", async () => {
    const onOpenSettings = vi.fn();
    const noTargetsPlan: ConvergePlan = {
      ...convergedPlan,
      plan: { ...convergedPlan.plan!, no_targets: true },
    };
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={vi.fn()}
        convergence={convergedReport}
        plan={noTargetsPlan}
        onOpenSettings={onOpenSettings}
      />,
    );
    expect(screen.getByText("No target folder set")).toBeInTheDocument();
    expect(screen.queryByText(/Every block is translated/)).not.toBeInTheDocument();
    expect(document.querySelector('[data-slot="hero-bring-up-to-date"]')).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Set target folder" }));
    expect(onOpenSettings).toHaveBeenCalledWith("settings:files");
  });

  it("opens the pre-flight plan dialog from Plan… and confirms into a run", async () => {
    const onBringUpToDate = vi.fn();
    render(
      <ConvergenceHero
        tabID="t1"
        onBringUpToDate={onBringUpToDate}
        convergence={driftedReport}
        plan={driftedPlan}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Plan…" }));

    // One row for each language of a collection: the blocks, and where their
    // translations come from.
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("docs");
    expect(within(dialog).getAllByRole("row")[1]).toHaveTextContent(/docs12408640$/);
    expect(dialog).toHaveTextContent("Recycled");
    expect(dialog).toHaveTextContent("Stored drafts");
    expect(dialog).toHaveTextContent("AI model");
    // The estimated tokens, and the sentence that says so.
    expect(dialog).toHaveTextContent("960");
    expect(dialog).toHaveTextContent("The number of tokens is an estimate");
    expect(dialog).toHaveAccessibleName("What will be translated");
    expect(dialog).toHaveAccessibleDescription("Nothing is written yet.");

    // Confirm launches the run and closes the dialog.
    // The dialog's confirm carries the same words as the action on the home.
    const confirm = within(dialog).getAllByRole("button", { name: "Translate 21 blocks" });
    await userEvent.click(confirm[confirm.length - 1]);
    await waitFor(() => expect(onBringUpToDate).toHaveBeenCalledTimes(1));
  });
});

describe("ConvergePlanDialog", () => {
  it("counts texts that are translated again, and names what no step translates", () => {
    const totals = {
      missing_target: 2,
      stale: 3,
      unanswered: 5,
      memory_exact: 1,
      ai_remaining: 0,
      out_of_reach: 9,
      to_translate: 10,
      token_estimate: 0,
    };
    render(
      <ConvergePlanDialog
        open
        onOpenChange={vi.fn()}
        plan={{ ...driftedPlan, plan: { ...driftedPlan.plan!, scopes: [totals], totals } }}
      />,
    );
    expect(screen.getAllByRole("row")[1]).toHaveTextContent(/^101000$/);
    expect(
      screen.getByText(
        "9 blocks stay as they are, because no step of the flow translates new text.",
      ),
    ).toBeInTheDocument();
  });

  it("renders the empty state when nothing is pending", () => {
    render(
      <ConvergePlanDialog open onOpenChange={vi.fn()} plan={convergedPlan} onConfirm={vi.fn()} />,
    );
    expect(screen.getByText("Every block is translated.")).toBeInTheDocument();
  });

  it("says there is nothing to translate when no collection has a target folder", () => {
    render(
      <ConvergePlanDialog
        open
        onOpenChange={vi.fn()}
        plan={{ ...convergedPlan, plan: { ...convergedPlan.plan!, no_targets: true } }}
        onConfirm={vi.fn()}
      />,
    );
    expect(
      screen.getByText("No collection has a target folder, so there is nothing to translate."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Every block is translated.")).not.toBeInTheDocument();
  });

  it("cancel closes without launching", async () => {
    const onOpenChange = vi.fn();
    const onConfirm = vi.fn();
    render(
      <ConvergePlanDialog
        open
        onOpenChange={onOpenChange}
        plan={driftedPlan}
        onConfirm={onConfirm}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(onConfirm).not.toHaveBeenCalled();
  });
});

describe("ConvergePlanDialog subscription wording", () => {
  const subscriptionPlan: ConvergePlan = {
    ...driftedPlan,
    plan: {
      ...driftedPlan.plan,
      provider: "claude-code",
      subscription: true,
      note: "AI work runs on your Claude subscription, so the tokens show the size of the work and are not billed one by one. Content-memory leverage counts exact-hash hits only. The token estimate is approximate. It counts the instructions, the voice, the blocks and the translations of the AI requests. It leaves out the tokens a model uses to reason.",
    },
  };

  it("shows the subscription line when the provider is claude-code", () => {
    render(
      <ConvergePlanDialog
        open
        onOpenChange={() => {}}
        plan={subscriptionPlan}
        onConfirm={() => {}}
      />,
    );
    expect(
      screen.getByText("AI work runs on your Claude subscription, with no per-token API cost."),
    ).toBeInTheDocument();
  });

  it("keeps the metered framing for API-key providers", () => {
    render(
      <ConvergePlanDialog open onOpenChange={() => {}} plan={driftedPlan} onConfirm={() => {}} />,
    );
    expect(screen.queryByText(/runs on your Claude subscription/)).not.toBeInTheDocument();
  });

  it("the hero notes the subscription while drifted", () => {
    render(
      <ConvergenceHero
        tabID="t1"
        convergence={driftedReport}
        plan={subscriptionPlan}
        onBringUpToDate={() => {}}
      />,
    );
    expect(screen.getByText(/AI runs on your Claude subscription\./)).toBeInTheDocument();
  });
});
