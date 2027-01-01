import { expect, it } from "vite-plus/test";
import { MARKETING } from "./components/Plans";
import catalog from "./generated/plans.json";

it("has a text for each plan of the catalog, and for no other", () => {
  expect(Object.keys(MARKETING)).toEqual(catalog.plans.map((plan) => plan.id));
});

it("has the name that the catalog has", () => {
  for (const plan of catalog.plans) {
    expect(MARKETING[plan.id as keyof typeof MARKETING].name).toBe(plan.name);
  }
});
