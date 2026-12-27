import { describe, expect, it, beforeEach } from "vite-plus/test";
import {
  searchPlan,
  isIntendedPlan,
  stashIntendedPlan,
  readIntendedPlan,
  clearIntendedPlan,
} from "./intended-plan";

function wipeCookies() {
  for (const c of document.cookie.split("; ")) {
    const name = c.split("=")[0];
    if (name) document.cookie = `${name}=; path=/; max-age=0`;
  }
}

describe("searchPlan", () => {
  it("keeps the known self-serve plans", () => {
    expect(searchPlan("team")).toBe("team");
    expect(searchPlan("team")).toBe("team");
  });

  it("drops non-self-serve and junk (the server re-validates anyway)", () => {
    expect(searchPlan("free")).toBeUndefined();
    expect(searchPlan("enterprise")).toBeUndefined();
    expect(searchPlan("deluxe")).toBeUndefined();
    expect(searchPlan(42)).toBeUndefined();
    expect(searchPlan(undefined)).toBeUndefined();
    expect(searchPlan(null)).toBeUndefined();
  });
});

describe("isIntendedPlan", () => {
  it("is a type guard for the self-serve ids", () => {
    expect(isIntendedPlan("team")).toBe(true);
    expect(isIntendedPlan("team")).toBe(true);
    expect(isIntendedPlan("free")).toBe(false);
    expect(isIntendedPlan(123)).toBe(false);
  });
});

describe("intended-plan cookie survives the auth round-trip", () => {
  beforeEach(wipeCookies);

  it("round-trips the plan (models the OIDC redirect: stash before login, read after return)", () => {
    stashIntendedPlan({ plan: "team" });
    // Simulates the app coming back up after the identity-provider redirect,
    // where the query string is gone but the cookie remains.
    expect(readIntendedPlan()).toEqual({ plan: "team" });
  });

  it("ignores the seat count of an earlier version's cookie", () => {
    document.cookie = `bowrain_intended_plan=${encodeURIComponent("plan=team&seats=3")}; path=/`;
    expect(readIntendedPlan()).toEqual({ plan: "team" });
  });

  it("returns null when nothing is stashed", () => {
    expect(readIntendedPlan()).toBeNull();
  });

  it("clears the stash once consumed", () => {
    stashIntendedPlan({ plan: "team" });
    clearIntendedPlan();
    expect(readIntendedPlan()).toBeNull();
  });

  it("ignores a tampered cookie carrying a non-self-serve plan", () => {
    document.cookie = `bowrain_intended_plan=${encodeURIComponent("plan=enterprise")}; path=/`;
    expect(readIntendedPlan()).toBeNull();
  });
});
