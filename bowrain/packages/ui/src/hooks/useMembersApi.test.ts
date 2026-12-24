import { describe, it, expect } from "vite-plus/test";
import type { Membership } from "../types/api";
import { buildNameResolver } from "./useMembersApi";

function member(userId: string, name: string): Membership {
  return {
    user_id: userId,
    workspace_id: "ws-1",
    role: "member",
    user: { id: userId, name },
  };
}

describe("buildNameResolver", () => {
  it("resolves a known user_id to its member's name", () => {
    const nameOf = buildNameResolver([member("u-1", "Ada Lovelace")]);
    expect(nameOf("u-1")).toBe("Ada Lovelace");
  });

  it.each(["", "   "])("falls back to the raw id when the name is blank (%j)", (name) => {
    expect(buildNameResolver([member("u-1", name)])("u-1")).toBe("u-1");
  });

  it("returns the raw id for an unknown user (former member, system actor)", () => {
    const nameOf = buildNameResolver([member("u-1", "Ada")]);
    expect(nameOf("00000000-unknown")).toBe("00000000-unknown");
  });

  it("returns an empty string for empty, null, or undefined ids", () => {
    const nameOf = buildNameResolver([member("u-1", "Ada")]);
    expect(nameOf("")).toBe("");
    expect(nameOf(null)).toBe("");
    expect(nameOf(undefined)).toBe("");
  });

  it("handles no members (loading / empty workspace) without throwing", () => {
    expect(buildNameResolver(undefined)("u-1")).toBe("u-1");
    expect(buildNameResolver([])("u-1")).toBe("u-1");
  });

  it("degrades to the raw id when a membership has no user (former member / system actor)", () => {
    // Regression: reading .name off an absent user threw during the resolver's
    // useMemo and blanked the whole Changes view.
    const orphan: Membership = { user_id: "u-9", workspace_id: "ws-1", role: "member" };
    const nameOf = buildNameResolver([orphan, member("u-1", "Ada")]);
    expect(nameOf("u-9")).toBe("u-9");
    expect(nameOf("u-1")).toBe("Ada");
  });

  it("trims surrounding whitespace from the resolved name", () => {
    const nameOf = buildNameResolver([member("u-1", "  Ada Lovelace  ")]);
    expect(nameOf("u-1")).toBe("Ada Lovelace");
  });
});
