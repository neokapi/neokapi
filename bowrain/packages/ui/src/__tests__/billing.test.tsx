import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { UsageBar } from "../components/billing/UsageBar";
import { SubscriptionBadge } from "../components/billing/SubscriptionBadge";
import { CreditLedger } from "../components/billing/CreditLedger";
import { ModelUsageTable } from "../components/billing/ModelUsageTable";
import { PlanComparisonTable } from "../components/billing/PlanComparisonTable";
import { PlanCard } from "../components/billing/PlanCard";
import type { CreditLedgerEntry, BillingPlan, BillingStatus } from "../types/api";
import type { ComparisonFeature } from "../components/billing/PlanComparisonTable";
import type { PlanFeature } from "../components/billing/PlanCard";

/** Shows the numbers and dates of a test in `tag`, as the app does in that language. */
function readIn(tag: string) {
  document.documentElement.lang = tag;
}

afterEach(() => {
  document.documentElement.removeAttribute("lang");
});

/** The text of an element, with a plain space for each kind of space. */
function plainText(element: Element | null): string {
  return (element?.textContent ?? "").replace(/\s/g, " ");
}

// ---------------------------------------------------------------------------
// UsageBar
// ---------------------------------------------------------------------------
describe("UsageBar", () => {
  const futureDate = new Date(Date.now() + 3 * 24 * 60 * 60 * 1000 + 5 * 60 * 60 * 1000);

  it("shows usage text with credits and percentage", () => {
    render(<UsageBar creditsUsed={300} creditsTotal={1000} resetsAt={futureDate} />);
    expect(screen.getByText("300 / 1K credits")).toBeInTheDocument();
    expect(screen.getByText("30%")).toBeInTheDocument();
  });

  it("shows countdown text", () => {
    render(<UsageBar creditsUsed={0} creditsTotal={1000} resetsAt={futureDate} />);
    expect(screen.getByText(/Resets in 3d/)).toBeInTheDocument();
  });

  it("shows 'Resetting now' when resetsAt is in the past", () => {
    const pastDate = new Date(Date.now() - 1000);
    render(<UsageBar creditsUsed={0} creditsTotal={1000} resetsAt={pastDate} />);
    expect(screen.getByText("Resetting now")).toBeInTheDocument();
  });

  it("handles zero total gracefully", () => {
    render(<UsageBar creditsUsed={0} creditsTotal={0} resetsAt={futureDate} />);
    expect(screen.getByText("0 / 0 credits")).toBeInTheDocument();
    expect(screen.getByText("0%")).toBeInTheDocument();
  });

  it("clamps percentage to 100 when used exceeds total", () => {
    render(<UsageBar creditsUsed={1500} creditsTotal={1000} resetsAt={futureDate} />);
    expect(screen.getByText("100%")).toBeInTheDocument();
  });

  it("has its numbers in the language of the app", () => {
    readIn("nb");
    const { container } = render(
      <UsageBar creditsUsed={1_250_000} creditsTotal={2_500_000} resetsAt={futureDate} />,
    );
    expect(plainText(container)).toContain("1,3 mill. / 2,5 mill.");
    expect(plainText(container)).toContain("50 %");
    expect(plainText(container)).toContain("3d");
  });
});

// ---------------------------------------------------------------------------
// SubscriptionBadge
// ---------------------------------------------------------------------------
describe("SubscriptionBadge", () => {
  it.each<[BillingPlan, string]>([
    ["free", "No plan"],
    ["team", "Team"],
    ["enterprise", "Enterprise"],
  ])("renders plan label for %s", (plan, label) => {
    render(<SubscriptionBadge plan={plan} />);
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  it.each<[BillingStatus, string]>([
    ["active", "Active"],
    ["trialing", "Trial"],
    ["unpaid", "Unpaid"],
    ["paused", "Paused"],
    ["past_due", "Past Due"],
    ["canceled", "Canceled"],
  ])("renders status label '%s' when provided", (status, label) => {
    render(<SubscriptionBadge plan="team" status={status} />);
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  it("hides status when not provided", () => {
    render(<SubscriptionBadge plan="team" />);
    expect(screen.getByText("Team")).toBeInTheDocument();
    expect(screen.queryByText("Active")).not.toBeInTheDocument();
    expect(screen.queryByText("Trial")).not.toBeInTheDocument();
    expect(screen.queryByText("Past Due")).not.toBeInTheDocument();
    expect(screen.queryByText("Canceled")).not.toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// CreditLedger
// ---------------------------------------------------------------------------
describe("CreditLedger", () => {
  function makeEntry(overrides: Partial<CreditLedgerEntry> = {}): CreditLedgerEntry {
    return {
      id: "entry-1",
      amount: -50,
      balanceAfter: 450,
      operation: "ai_translation",
      createdAt: "2026-03-20T10:30:00Z",
      ...overrides,
    };
  }

  it("renders table with entries", () => {
    const entries = [
      makeEntry({ id: "e1", operation: "ai_translation", amount: -50, balanceAfter: 450 }),
      makeEntry({ id: "e2", operation: "purchase", amount: 1000, balanceAfter: 1450 }),
    ];
    render(<CreditLedger entries={entries} />);
    // Operation labels appear in both filter buttons and table cells
    expect(screen.getAllByText("AI translation").length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText("Credit pack").length).toBeGreaterThanOrEqual(1);
    // Verify table headers are present
    expect(screen.getByText("Date")).toBeInTheDocument();
    expect(screen.getByText("Operation")).toBeInTheDocument();
    expect(screen.getByText("Amount")).toBeInTheDocument();
    expect(screen.getByText("Balance")).toBeInTheDocument();
  });

  it("shows the grant of a plan without a limit as unlimited", () => {
    const grant = 2 ** 62;
    render(
      <CreditLedger
        entries={[makeEntry({ operation: "plan_grant", amount: grant, balanceAfter: grant })]}
      />,
    );
    expect(screen.getAllByText("Unlimited")).toHaveLength(2);
    expect(screen.queryByText(/4611686/)).toBeNull();
  });

  it("offers every operation the window charged, not only those on the page", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1", operation: "ai_translation" })]}
        operations={["ai_translation", "automation_run", "plan_reset"]}
        onOperationChange={() => {}}
      />,
    );
    // Chips come from the server's whole-window totals; the page holds one row.
    expect(screen.getByRole("button", { name: "Automation run" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Monthly reset" })).toBeInTheDocument();
    expect(screen.getAllByText("AI translation")).toHaveLength(2);
  });

  it("names a flow run's AI spend", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1", operation: "ai_flow_run", amount: -120 })]}
        operations={["ai_flow_run", "ai_translation"]}
        onOperationChange={() => {}}
      />,
    );
    expect(screen.getAllByText("AI flow run")).toHaveLength(2);
  });

  it("names an extraction's AI spend", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1", operation: "ai_extraction", amount: -42 })]}
        operations={["ai_extraction", "ai_translation"]}
        onOperationChange={() => {}}
      />,
    );
    expect(screen.getAllByText("Reading for terms")).toHaveLength(2);
  });

  it("shows 'No transactions found' when empty", () => {
    render(<CreditLedger entries={[]} />);
    expect(screen.getByText("No transactions found")).toBeInTheDocument();
  });

  it("reports the chosen operation instead of filtering the page itself", async () => {
    const user = userEvent.setup();
    const onOperationChange = vi.fn();
    const entries = [
      makeEntry({ id: "e1", operation: "ai_translation", amount: -50 }),
      makeEntry({ id: "e2", operation: "purchase", amount: 1000 }),
    ];
    render(
      <CreditLedger
        entries={entries}
        operations={["ai_translation", "purchase"]}
        operation="all"
        onOperationChange={onOperationChange}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Credit pack" }));

    expect(onOperationChange).toHaveBeenCalledWith("purchase");
    // The rows are the server's answer: the component never drops one itself.
    expect(screen.getAllByText("AI translation")).toHaveLength(2);
  });

  it("does not show filter chips without an operation handler", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1" })]}
        operations={["ai_translation", "purchase"]}
      />,
    );
    expect(screen.queryByRole("button", { name: "All" })).not.toBeInTheDocument();
  });

  it("does not show filter chips when the window charged one operation", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1" })]}
        operations={["ai_translation"]}
        onOperationChange={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: "All" })).not.toBeInTheDocument();
  });

  it("pages on the server's total, not on the rows it was handed", async () => {
    const user = userEvent.setup();
    const onOffsetChange = vi.fn();
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1" }), makeEntry({ id: "e2" })]}
        total={57}
        limit={2}
        offset={0}
        onOffsetChange={onOffsetChange}
      />,
    );

    expect(screen.getByTestId("ledger-range")).toHaveTextContent("1–2 of 57");
    expect(screen.getByTestId("ledger-prev")).toBeDisabled();

    await user.click(screen.getByTestId("ledger-next"));
    expect(onOffsetChange).toHaveBeenCalledWith(2);
  });

  it("hides the pager when the window fits on one page", () => {
    render(
      <CreditLedger
        entries={[makeEntry({ id: "e1" })]}
        total={1}
        limit={25}
        offset={0}
        onOffsetChange={() => {}}
      />,
    );
    expect(screen.queryByTestId("ledger-next")).not.toBeInTheDocument();
  });

  it("shows reference ID truncated to 8 chars", () => {
    const entries = [makeEntry({ id: "e1", referenceId: "abcdefghijklmnop" })];
    render(<CreditLedger entries={entries} />);
    expect(screen.getByText("abcdefgh")).toBeInTheDocument();
  });

  it("has its dates and numbers in the language of the app", () => {
    readIn("nb");
    render(
      <CreditLedger
        entries={[makeEntry({ amount: -12_400, balanceAfter: 1_250_000 })]}
        total={1_234}
        limit={1}
        onOffsetChange={() => {}}
      />,
    );
    const [, row] = screen.getAllByRole("row");
    const [date, , amount, balance] = Array.from(row.children, plainText);
    expect(date).toMatch(/^20\. mars,? /);
    expect(amount).toBe("−12,4k");
    expect(balance).toBe("1,3 mill.");
    expect(plainText(screen.getByTestId("ledger-range"))).toBe("1–1 of 1 234");
  });

  it("has a label for each use of AI that the server records", () => {
    render(
      <CreditLedger
        entries={[]}
        operations={["context_scan", "ai_fix"]}
        onOperationChange={() => {}}
      />,
    );
    expect(screen.getByRole("button", { name: "Context scan" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Suggested rewrite" })).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// ModelUsageTable
// ---------------------------------------------------------------------------
describe("ModelUsageTable", () => {
  const translate = {
    model: "model-1",
    operation: "translate",
    prompt_tokens: 1_250_000,
    output_tokens: 9_500,
    total_tokens: 1_259_500,
    call_count: 8_500,
  };

  it("shows the tokens, the calls and the time", () => {
    render(
      <ModelUsageTable
        entries={[translate, { ...translate, operation: "context_scan" }]}
        runnerEntries={[{ operation: "automation", total_seconds: 2_340, count: 58 }]}
      />,
    );
    const cells = Array.from(screen.getAllByRole("row")[1].children, plainText);
    expect(cells).toEqual(["model-1", "Translation", "1.3M", "9.5K", "1.3M", "8,500"]);
    expect(screen.getByText("Context scan")).toBeInTheDocument();
    expect(screen.getByText("39m")).toBeInTheDocument();
  });

  it("has its numbers in the language of the app", () => {
    readIn("nb");
    render(
      <ModelUsageTable
        entries={[translate]}
        runnerEntries={[{ operation: "automation", total_seconds: 5_400, count: 1_200 }]}
      />,
    );
    const rows = screen.getAllByRole("row");
    expect(Array.from(rows[1].children, plainText).slice(2)).toEqual([
      "1,3 mill.",
      "9,5k",
      "1,3 mill.",
      "8 500",
    ]);
    expect(Array.from(rows[3].children, plainText).slice(1)).toEqual(["1,5t", "1 200"]);
  });
});

// ---------------------------------------------------------------------------
// PlanComparisonTable
// ---------------------------------------------------------------------------
describe("PlanComparisonTable", () => {
  const features: ComparisonFeature[] = [
    {
      label: "Weekly credits",
      values: { free: "10K", team: "2M", enterprise: "Custom" },
    },
    {
      label: "Git connectors",
      values: { free: false, team: true, enterprise: true },
    },
  ];

  it("renders all plan columns", () => {
    render(<PlanComparisonTable features={features} />);
    expect(screen.getByText("Free")).toBeInTheDocument();
    expect(screen.getByText("Team")).toBeInTheDocument();
    expect(screen.getByText("Enterprise")).toBeInTheDocument();
  });

  it("marks recommended plan", () => {
    render(<PlanComparisonTable features={features} recommendedPlan="enterprise" />);
    expect(screen.getByText("Recommended").closest("th")).toHaveTextContent("Enterprise");
  });

  it("recommends Team by default", () => {
    render(<PlanComparisonTable features={features} />);
    expect(screen.getByText("Recommended").closest("th")).toHaveTextContent("Team");
  });

  it("renders string values as text", () => {
    render(<PlanComparisonTable features={features} />);
    expect(screen.getByText("10K")).toBeInTheDocument();
    expect(screen.getByText("2M")).toBeInTheDocument();
    expect(screen.getByText("Custom")).toBeInTheDocument();
  });

  it("renders feature labels", () => {
    render(<PlanComparisonTable features={features} />);
    expect(screen.getByText("Weekly credits")).toBeInTheDocument();
    expect(screen.getByText("Git connectors")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// PlanCard
// ---------------------------------------------------------------------------
describe("PlanCard", () => {
  const defaultFeatures: PlanFeature[] = [
    { label: "API access", included: true },
    { label: "SSO", included: false },
  ];

  it("renders plan name, price, and credits", () => {
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        period="month"
        credits="2M monthly credits"
        features={defaultFeatures}
      />,
    );
    expect(screen.getByText("Team")).toBeInTheDocument();
    expect(screen.getByText("$49")).toBeInTheDocument();
    expect(screen.getByText("/month")).toBeInTheDocument();
    expect(screen.getByText("2M monthly credits")).toBeInTheDocument();
  });

  it("renders feature list", () => {
    render(
      <PlanCard plan="team" name="Team" price="$49" credits="500K" features={defaultFeatures} />,
    );
    expect(screen.getByText("API access")).toBeInTheDocument();
    expect(screen.getByText("SSO")).toBeInTheDocument();
  });

  it("shows Recommended badge when recommended=true", () => {
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        recommended
      />,
    );
    expect(screen.getByText("Recommended")).toBeInTheDocument();
  });

  it("does not show Recommended badge when recommended=false", () => {
    render(
      <PlanCard plan="team" name="Team" price="$49" credits="500K" features={defaultFeatures} />,
    );
    expect(screen.queryByText("Recommended")).not.toBeInTheDocument();
  });

  it("button shows 'Current plan' and is disabled when current=true", () => {
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        current
      />,
    );
    const button = screen.getByRole("button", { name: "Current plan" });
    expect(button).toBeInTheDocument();
    expect(button).toBeDisabled();
  });

  it("button shows default 'Select' label when not current", () => {
    render(
      <PlanCard plan="team" name="Team" price="$49" credits="500K" features={defaultFeatures} />,
    );
    expect(screen.getByRole("button", { name: "Select" })).toBeInTheDocument();
  });

  it("button shows custom ctaLabel", () => {
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        ctaLabel="Get Started"
      />,
    );
    expect(screen.getByRole("button", { name: "Get Started" })).toBeInTheDocument();
  });

  it("calls onSelect when button clicked", async () => {
    const user = userEvent.setup();
    const handleSelect = vi.fn();
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        onSelect={handleSelect}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Select" }));
    expect(handleSelect).toHaveBeenCalledTimes(1);
  });

  it("does not call onSelect when current (button disabled)", async () => {
    const user = userEvent.setup();
    const handleSelect = vi.fn();
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        current
        onSelect={handleSelect}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Current plan" }));
    expect(handleSelect).not.toHaveBeenCalled();
  });

  it("renders description when provided", () => {
    render(
      <PlanCard
        plan="team"
        name="Team"
        price="$49"
        credits="500K"
        features={defaultFeatures}
        description="Best for small teams"
      />,
    );
    expect(screen.getByText("Best for small teams")).toBeInTheDocument();
  });
});
