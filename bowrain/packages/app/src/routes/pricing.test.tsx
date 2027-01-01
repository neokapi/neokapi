import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider, type ApiAdapter } from "@neokapi/ui";
import { describe, expect, it } from "vite-plus/test";
import catalog from "../generated/plans.json";
import { PricingRoute } from "./pricing";

/** A number of credits as the page shows it, such as "1M". */
const compact = (n: number) => (n >= 1_000_000 ? n / 1_000_000 + "M" : n / 1000 + "K");

const NO_END = "Payment is not open yet. Until then, your trial does not end.";

/** Shows the page of a server that takes payments, or does not. */
async function show(paymentOpen: boolean) {
  const api = {
    getPublicPlatformConfig: async () => ({ payment_open: paymentOpen }),
  } as unknown as ApiAdapter;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ApiProvider adapter={api}>
        <PricingRoute />
      </ApiProvider>
    </QueryClientProvider>,
  );
  await waitFor(() => expect(client.isFetching()).toBe(0));
}

/** Opens a question and returns its answer. */
async function answer(question: string) {
  const button = screen.getByRole("button", { name: question });
  await userEvent.click(button);
  return button.closest("[data-slot=collapsible]")?.textContent ?? "";
}

describe("the pricing page", () => {
  it("has the prices, the credits and the days of the generated catalog", async () => {
    const team = catalog.plans.find((p) => p.id === "team");
    const price = "$" + (team?.priceCents ?? 0) / 100;
    const { credits, priceCents } = catalog.creditPack;
    await show(true);

    expect(screen.getByText(price)).toBeTruthy();
    expect(screen.getByText("a month for each workspace")).toBeTruthy();
    const monthly = compact(team?.monthlyCredits ?? 0);
    expect(
      screen.getByText(monthly + " AI credits each month, shared by the workspace"),
    ).toBeTruthy();
    const prices = within(screen.getByRole("row", { name: /^Price/ }));
    expect(prices.getByText(price + " a month for each workspace")).toBeTruthy();
    expect(screen.getByText("Everyone included")).toBeTruthy();
    expect(await answer("What do you pay for on Team?")).toContain(
      "You pay " + price + " a month for each workspace",
    );
    const aiCredits = within(screen.getByRole("row", { name: /^AI credits/ }));
    expect(aiCredits.getByText("Agreed with you")).toBeTruthy();
    expect(screen.getByText("Additional AI credits")).toBeTruthy();
    expect(screen.getByText("25 markets, 3 brands")).toBeTruthy();
    expect(
      screen.getByText("Start with " + catalog.trialDays + " free days. You need a card."),
    ).toBeTruthy();
    expect(await answer("How does the trial work?")).toContain(
      catalog.trialDays + " days of Team and " + compact(catalog.trialGrantCredits) + " AI credits",
    );
    expect(await answer("What happens when the credits run out?")).toContain(
      compact(credits) + " credits for $" + priceCents / 100,
    );
  });

  it("has the plans that are sold, and no other", async () => {
    await show(true);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Feature",
      "TeamRecommended",
      "Enterprise",
    ]);
    expect(document.body.textContent).not.toMatch(/\bFree\b/);
  });

  it("states that a trial has no end while payment is closed", async () => {
    await show(false);
    expect(screen.getByText(NO_END)).toBeTruthy();
    expect(
      screen.getByText("Try Team for " + catalog.trialDays + " days, without a card."),
    ).toBeTruthy();
    const trial = await answer("How does the trial work?");
    expect(trial).toContain("You need no card.");
    expect(trial).toContain(NO_END);
    expect(await answer("What happens when the credits run out?")).toContain(
      "Credit packs are not for sale yet.",
    );
    expect(await answer("Can I create more workspaces?")).toContain("needs no subscription");
  });

  it("states what a further workspace needs while payment is open", async () => {
    await show(true);
    expect(screen.queryByText(NO_END)).toBeNull();
    const trial = await answer("How does the trial work?");
    expect(trial).toContain("The trial starts when you enter a card");
    expect(trial).not.toContain(NO_END);
    expect(await answer("Can I create more workspaces?")).toContain(
      "It needs a subscription before its first change.",
    );
  });
});
