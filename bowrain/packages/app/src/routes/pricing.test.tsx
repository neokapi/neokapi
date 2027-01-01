import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiProvider, type ApiAdapter } from "@neokapi/ui";
import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";
import catalog from "../generated/plans.json";
import { PLAN_TEXTS, PricingRoute } from "./pricing";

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
  it("has a text for each plan of the generated catalog, and for no other", () => {
    expect(Object.keys(PLAN_TEXTS)).toEqual(catalog.plans.map((p) => p.id));
    for (const text of Object.values(PLAN_TEXTS)) {
      expect(text().description).not.toBe("");
    }
  });

  it("has a card for each plan with its price, credits and members", async () => {
    await show(true);
    const cards = screen.getAllByTestId("plan-card");
    expect(cards).toHaveLength(catalog.plans.length);
    for (const [i, plan] of catalog.plans.entries()) {
      const card = within(cards[i]);
      expect(card.getByText(plan.name)).toBeTruthy();
      expect(card.getByText(PLAN_TEXTS[plan.id]().description)).toBeTruthy();
      if (plan.priceCents === null) {
        expect(card.getByText("Custom")).toBeTruthy();
        expect(card.getByText("Additional AI credits")).toBeTruthy();
        expect(card.getByRole("button", { name: "Contact sales" })).toBeTruthy();
        continue;
      }
      expect(card.getByText("$" + plan.priceCents / 100)).toBeTruthy();
      expect(card.getByText("a month plus VAT")).toBeTruthy();
      expect(card.getByText(compact(plan.monthlyCredits) + " AI credits each month")).toBeTruthy();
      expect(
        card.getByText(plan.maxMembers === -1 ? "Everyone included" : plan.maxMembers + " person"),
      ).toBeTruthy();
      expect(card.getByText(plan.maxMarkets + " markets")).toBeTruthy();
      expect(card.getByText(plan.maxBrands + " brands")).toBeTruthy();
      expect(card.getByRole("button", { name: "Start your trial" })).toBeTruthy();
    }
  });

  it("has the prices, the credits and the days in the answers and in the table", async () => {
    const { credits, priceCents } = catalog.creditPack;
    await show(true);
    const prices = within(screen.getByRole("row", { name: /^Price/ }));
    const paid = await answer("What do you pay for?");
    const monthly = await answer("How do the monthly credits work?");
    for (const plan of catalog.plans.filter((p) => p.selfServe)) {
      const price = "$" + (plan.priceCents ?? 0) / 100;
      expect(prices.getByText(price + " a month for each workspace")).toBeTruthy();
      expect(paid).toContain(price + " for " + plan.name);
      expect(monthly).toContain(compact(plan.monthlyCredits) + " on " + plan.name);
    }
    const aiCredits = within(screen.getByRole("row", { name: /^AI credits/ }));
    expect(aiCredits.getByText("Agreed with you")).toBeTruthy();
    expect(screen.getByRole("row", { name: /^Members/ }).textContent).toBe(
      "Members" +
        catalog.plans.map((p) => (p.maxMembers === -1 ? "Unlimited" : p.maxMembers)).join(""),
    );
    expect(
      screen.getByText("Start with " + catalog.trialDays + " free days. You need a card."),
    ).toBeTruthy();
    expect(await answer("How does the trial work?")).toContain(
      catalog.trialDays + " free days and " + compact(catalog.trialGrantCredits) + " AI credits",
    );
    expect(await answer("What happens when the credits run out?")).toContain(
      compact(credits) + " credits for $" + priceCents / 100,
    );
  });

  it("has the plans that are sold, and no other", async () => {
    await show(true);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Feature",
      ...catalog.plans.map((p) => p.name + (p.id === catalog.trialPlan ? "Recommended" : "")),
    ]);
    expect(document.body.textContent).not.toMatch(/\bFree\b/);
  });

  describe("the button of a plan", () => {
    const realLocation = window.location;
    beforeEach(() => {
      Object.defineProperty(window, "location", {
        configurable: true,
        writable: true,
        value: Object.assign({}, realLocation, { href: "https://app.example/pricing" }),
      });
    });
    afterEach(() => {
      Object.defineProperty(window, "location", { configurable: true, value: realLocation });
    });

    it("carries the plan through the sign-in, and only when payment is open", async () => {
      await show(true);
      for (const [i, plan] of catalog.plans.filter((p) => p.selfServe).entries()) {
        await userEvent.click(screen.getAllByRole("button", { name: "Start your trial" })[i]);
        expect(window.location.href).toBe("/?plan=" + plan.id);
      }
      cleanup();
      await show(false);
      await userEvent.click(screen.getAllByRole("button", { name: "Start your trial" })[0]);
      expect(window.location.href).toBe("/api/v1/auth/login");
    });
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
