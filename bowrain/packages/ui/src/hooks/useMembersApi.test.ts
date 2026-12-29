import { describe, it, expect } from "vite-plus/test";
import type { Membership } from "../types/api";
import { actorLabel, auditActorName, buildNameResolver, memberLabel } from "./useMembersApi";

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

  it.each(["", "   "])("calls a member whose name is blank (%j) an unnamed member", (name) => {
    expect(buildNameResolver([member("u-1", name)])("u-1")).toBe("Unnamed member");
  });

  it.each(["x7Qp2LmA", "01a2b94b-d9db-798a-b696-62508756b118"])(
    "calls the account %s of nobody in the workspace a former member",
    (id) => {
      expect(buildNameResolver([member("u-1", "Ada")])(id)).toBe("Former member");
      expect(buildNameResolver(undefined)(id)).toBe(id);
    },
  );

  it.each(["system", "agent/claude", "Reginald", "reginald", "anna1234", "Ada Lind", "kapi"])(
    "returns %s, which is no account, as it is",
    (actor) => {
      expect(buildNameResolver([member("u-1", "Ada")])(actor)).toBe(actor);
    },
  );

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

  it("calls a member without a user record an unnamed member", () => {
    const orphan: Membership = { user_id: "u-9", workspace_id: "ws-1", role: "member" };
    const nameOf = buildNameResolver([orphan, member("u-1", "Ada")]);
    expect(nameOf("u-9")).toBe("Unnamed member");
    expect(nameOf("u-1")).toBe("Ada");
  });

  it("trims surrounding whitespace from the resolved name", () => {
    const nameOf = buildNameResolver([member("u-1", "  Ada Lovelace  ")]);
    expect(nameOf("u-1")).toBe("Ada Lovelace");
  });
});

describe("memberLabel", () => {
  const joined = { ...member("u-1", ""), joined_at: "2026-11-14T09:00:00Z" };

  it("is the name of a member who has one", () => {
    expect(memberLabel({ ...joined, user: { id: "u-1", name: " Ada " } })).toBe("Ada");
  });

  it("tells members with no name apart by the date they joined, never by the id", () => {
    expect(memberLabel(joined)).toMatch(/^Unnamed member, joined .*2026/);
    expect(memberLabel(member("u-1", ""))).toBe("Unnamed member");
  });
});

describe("auditActorName", () => {
  const nameOf = auditActorName([member("u-1", "Ada"), member("u-2", "")]);

  it("names a member, and shows no id for anybody else", () => {
    expect(nameOf("u-1")).toBe("Ada");
    expect(nameOf("u-2")).toBe("Unnamed member");
    expect(nameOf("u-gone")).toBe("Not a member");
  });

  it.each(["system", "server", "agent/claude", "tool/kapi"])("keeps the machine actor %s", (a) => {
    expect(nameOf(a)).toBe(a);
  });

  it("claims nothing about a person before the members are read", () => {
    expect(auditActorName(undefined)("u-1")).toBe("");
  });
});

describe("actorLabel", () => {
  it("is the name the server sent", () => {
    expect(actorLabel("u-1", " Ada ")).toBe("Ada");
    expect(actorLabel("u-1", "claude-code")).toBe("claude-code");
  });

  it("is Someone for a person the server has no name for, never the id", () => {
    expect(actorLabel("x7Qp2LmA", "")).toBe("Someone");
    expect(actorLabel("x7Qp2LmA", "Former member")).toBe("Former member");
    expect(actorLabel(undefined, undefined)).toBe("Someone");
  });

  it("is the id of a machine", () => {
    expect(actorLabel("system", "")).toBe("system");
    expect(actorLabel("ai/openai", undefined)).toBe("ai/openai");
  });
});
