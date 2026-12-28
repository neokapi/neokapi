import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vite-plus/test";
import catalog from "../generated/plans.json";
import { PricingRoute } from "./pricing";

describe("the pricing page", () => {
  it("has the prices and the credits of the generated catalog", async () => {
    const team = catalog.plans.find((p) => p.id === "team");
    const price = "$" + (team?.priceCents ?? 0) / 100;
    const { credits, priceCents } = catalog.creditPack;
    render(<PricingRoute />);

    expect(screen.getByText(price)).toBeTruthy();
    const editors = within(screen.getByRole("row", { name: /^Editors/ }));
    expect(editors.getByText(price + " a month each")).toBeTruthy();
    expect(screen.getByText("25 markets, 3 brands")).toBeTruthy();
    expect(screen.getByText("2 markets, 1 brand")).toBeTruthy();
    expect(screen.getByText(catalog.freeProjects + " projects")).toBeTruthy();
    const projects = within(screen.getByRole("row", { name: /^Projects/ }));
    expect(projects.getByText(String(catalog.freeProjects))).toBeTruthy();
    expect(projects.getAllByText("Unlimited")).toHaveLength(2);

    await userEvent.click(
      screen.getByRole("button", { name: "What happens when the credits run out?" }),
    );
    expect(screen.getByText(/Nothing is ever bought by itself/).textContent).toContain(
      credits / 1000 + "K credits for $" + priceCents / 100,
    );
  });
});
