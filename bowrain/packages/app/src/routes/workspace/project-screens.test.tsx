// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ApiAdapter, PermissionName } from "@neokapi/ui";
import {
  QuestionScreen,
  memberName,
  type ProjectScreensPort,
  type RulesDecideView,
} from "@neokapi/project-screens";
import { DECIDE_IDS, DECIDE_VIEW } from "@neokapi/project-screens/fixtures";
import { FERNWELL_MEMBERS, fixtureScreensPort } from "./project-screens-fixture-port";
import { bowrainOpens, permittedPort, restScreensPort } from "./project-screens-port";

/** What a member holding exactly `held` may do. */
const holding =
  (...held: PermissionName[]) =>
  (p: PermissionName) =>
    held.includes(p);

const MEMBER = holding("view_content", "review", "manage_terms");
const VIEWER = holding();

/** A question of the review queue, read through the port. */
const question = (port: ProjectScreensPort, id: string = DECIDE_IDS.store) => (
  <QuestionScreen port={port} id={id} onAnswered={vi.fn()} gone="It no longer waits." />
);

describe("a question in the review queue", () => {
  it("offers Keep to a member who governs rules", async () => {
    render(question(permittedPort(fixtureScreensPort(), MEMBER)));
    expect(await screen.findByRole("button", { name: /^Keep/ })).toBeInTheDocument();
  });

  it("draws no Keep, Not a rule or Later for a member who governs no rule", async () => {
    const { container } = render(
      question(permittedPort(fixtureScreensPort(), holding("view_content", "review"))),
    );
    await waitFor(() => expect(container.querySelector("h2, h3")).not.toBeNull());
    expect(screen.queryByRole("button", { name: /^Keep/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Not a rule/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Later/ })).toBeNull();
  });
});

describe("who a question is assigned to", () => {
  const assigned = async (): Promise<RulesDecideView> => ({
    ...DECIDE_VIEW,
    decisions: DECIDE_VIEW.decisions.map((d) =>
      d.id === DECIDE_IDS.quickcast
        ? { ...d, assignee: { kind: "person", name: "Ada Lind" }, assignee_id: "u-ada" }
        : d,
    ),
  });

  it("is shown, and changed to another member", async () => {
    const assign = vi.fn(async () => {});
    render(
      question(
        permittedPort(fixtureScreensPort({ decideView: assigned, assign }), MEMBER),
        DECIDE_IDS.quickcast,
      ),
    );
    const held = await screen.findByRole("combobox", { name: "Assigned to" });
    expect(held).toHaveTextContent("Ada Lind");
    await userEvent.click(held);
    await userEvent.click(await screen.findByRole("option", { name: "Mira Holt" }));
    expect(assign).toHaveBeenCalledWith(DECIDE_IDS.quickcast, "u-mira");
  });

  it("is no choice for a member who governs no rule", async () => {
    const { container } = render(
      question(
        permittedPort(fixtureScreensPort({ decideView: assigned }), holding("view_content")),
        DECIDE_IDS.quickcast,
      ),
    );
    await waitFor(() => expect(container.querySelector("h2, h3")).not.toBeNull());
    expect(screen.queryByRole("combobox", { name: "Assigned to" })).toBeNull();
  });

  it("offers the members the server says decide in the project", async () => {
    const members = [{ id: "u-ada", name: "Ada Lind", me: true }];
    const getRuleAssignees = vi.fn(async () => members);
    const port = restScreensPort({ getRuleAssignees } as unknown as ApiAdapter, {
      ws: "acme",
      projectId: "p1",
      stream: "main",
    });
    await expect(port.members?.()).resolves.toEqual(members);
    expect(getRuleAssignees).toHaveBeenCalledWith("acme", "p1", "main");
  });

  it("keeps the members from a member who assigns nothing", async () => {
    const port = permittedPort(fixtureScreensPort(), holding("view_content"));
    expect(port.members).toBeUndefined();
    await expect(permittedPort(fixtureScreensPort(), MEMBER).members?.()).resolves.toEqual(
      FERNWELL_MEMBERS,
    );
  });
});

describe("a person's name on the screens", () => {
  const nameOf = (id: string) => (id === "u-mira" ? "Mira Holt" : id);

  it("shows a person the server names by their id under their member name", () => {
    expect(memberName({ kind: "person", name: "u-mira" }, nameOf)).toBe("Mira Holt");
    expect(memberName({ kind: "person", name: "Ada Lind" }, nameOf)).toBe("Ada Lind");
  });

  it("shows a person with no name as a member, never as the reader", () => {
    expect(memberName({ kind: "person" }, nameOf)).toBe("A member");
  });

  it("leaves an assistant or a tool to the screens", () => {
    expect(memberName({ kind: "agent", name: "claude" }, nameOf)).toBeUndefined();
    expect(memberName({ kind: "tool", name: "kapi" }, nameOf)).toBeUndefined();
  });
});

describe("the port", () => {
  it("asks for the questions without their counts, and for the counts apart", async () => {
    const getDecideView = vi.fn(async () => DECIDE_VIEW);
    const api = { getDecideView } as unknown as ApiAdapter;
    const scope = { ws: "acme", projectId: "p1", stream: "main" };
    const port = permittedPort(restScreensPort(api, scope), holding("view_content"));
    await port.decideView();
    expect(getDecideView).toHaveBeenLastCalledWith("acme", "p1", "main", { counts: false });
    const { signal } = new AbortController();
    await port.decideCounts?.(signal);
    expect(getDecideView).toHaveBeenLastCalledWith("acme", "p1", "main", { signal });
  });

  it("opens Home, a document, Rules, the kept rules and the Source content page", () => {
    expect(bowrainOpens({ kind: "overview" })).toBe(true);
    expect(bowrainOpens({ kind: "reader", path: "a.md" })).toBe(true);
    expect(bowrainOpens({ kind: "rules" })).toBe(true);
    expect(bowrainOpens({ kind: "kept" })).toBe(true);
    expect(bowrainOpens({ kind: "blocks" })).toBe(true);
    expect(bowrainOpens({ kind: "checks" })).toBe(false);
    expect(bowrainOpens({ kind: "setup" })).toBe(false);
    expect(bowrainOpens({ kind: "connect-assistant" })).toBe(false);
  });
});

describe("who may answer a question", () => {
  it("counts the content memory permission the server reports as manage_memory", () => {
    expect(permittedPort(fixtureScreensPort(), holding("manage_memory")).decide).toBeDefined();
    expect(permittedPort(fixtureScreensPort(), VIEWER).decide).toBeUndefined();
  });

  it("shows the server's refusal in the question's pane", async () => {
    // A voice-only member sees Keep on a name; the server refuses it, since a
    // name takes the terms permission.
    const decide = vi.fn(async () => {
      throw new Error("deciding a term needs the manage_terms permission");
    });
    const { container } = render(
      question(permittedPort(fixtureScreensPort({ decide }), holding("manage_voice"))),
    );
    await userEvent.click(await screen.findByRole("button", { name: /^Keep/ }));
    await waitFor(() =>
      expect(container.querySelector("[data-slot='decide-refused']")).toHaveTextContent(
        "deciding a term needs the manage_terms permission",
      ),
    );
  });
});
