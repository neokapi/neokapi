import { render, screen, within } from "./testUtils";
import { describe, it, expect, vi } from "vite-plus/test";
import { WhatChanged, changesOf } from "../components/WhatChanged";
import { AGENT_SESSION, COUNTED, HOME_FEED, KEPT_DAY } from "../stories/fixtures/home";
import { EMPTY_FEED, feedEntry, feedGroup } from "../stories/fixtures/contextFeed";
import type { ContextFeed } from "../types/api";

const sessions = () =>
  Array.from(document.querySelectorAll<HTMLElement>("[data-slot='what-changed-session']"));
const feedOf = (...groups: ContextFeed["groups"]): ContextFeed => ({ ...HOME_FEED, groups });

describe("what changed", () => {
  it("lists a rule once, in the state it is in now", () => {
    render(<WhatChanged projectKey="kapimart" feed={feedOf(KEPT_DAY)} onOpen={vi.fn()} />);
    const rows = document.querySelectorAll("[data-slot='what-changed-entry']");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent(/kept$/);
  });

  it("leaves out a session that only counted evidence", () => {
    expect(changesOf([COUNTED, AGENT_SESSION]).map((c) => c.group.id)).toEqual(["sess-1"]);
  });

  it("keeps a session that checked files and changed no rule", () => {
    const checked = feedGroup({ id: "checked", checked: 3, files: 3 });
    expect(changesOf([checked])).toEqual([{ group: checked, rows: [] }]);
  });

  it("says what came from a file, and leaves out the note of who wrote one", () => {
    const note = (text: string) => ({ kind: "import", subject: { kind: "note" as const, text } });
    const day = feedGroup({
      id: "day",
      actor: { kind: "person" },
      entries: [
        feedEntry({
          id: "a",
          ...note("decision record context/state, 285 decisions"),
          import: { source: "decisions", path: "context/state", count: 285 },
        }),
        feedEntry({ id: "b", ...note("who wrote context/terms.ktb, from its git history") }),
      ],
    });
    render(<WhatChanged projectKey="kapimart" feed={feedOf(day)} onOpen={vi.fn()} />);
    const rows = document.querySelectorAll("[data-slot='what-changed-entry']");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("285 decisions from context/state");
  });

  it("shows the first rules of a session and how many more it has", () => {
    render(<WhatChanged projectKey="kapimart" feed={feedOf(AGENT_SESSION)} onOpen={vi.fn()} />);
    expect(document.querySelectorAll("[data-slot='what-changed-entry']")).toHaveLength(3);
    expect(sessions()[0]).toHaveTextContent("and 2 more");
  });

  it("lists the translations the app recycled by itself at their time", () => {
    const early = feedGroup({ id: "early", last: "2026-11-12T08:00:00Z", checked: 1 });
    const late = feedGroup({ id: "late", last: "2026-11-12T10:00:00Z", checked: 1 });
    const recycled = { blocks: 12, at: "2026-11-12T09:00:00Z" };
    const { rerender } = render(
      <WhatChanged
        projectKey="kapimart"
        feed={feedOf(late, early)}
        recycled={recycled}
        onOpen={vi.fn()}
      />,
    );
    const rows = Array.from(document.querySelectorAll("[data-slot='what-changed'] > ul > li"));
    expect(rows.map((r) => r.getAttribute("data-slot"))).toEqual([
      "what-changed-session",
      "what-changed-recycled",
      "what-changed-session",
    ]);
    expect(rows[1]).toHaveTextContent("12 blocks recycled");

    rerender(
      <WhatChanged projectKey="kapimart" feed={EMPTY_FEED} recycled={recycled} onOpen={vi.fn()} />,
    );
    expect(screen.queryByText("Nothing has changed yet")).not.toBeInTheDocument();
    expect(document.querySelector("[data-slot='what-changed-recycled']")).toBeInTheDocument();
  });

  it("names the project beside each session over all projects, and only there", () => {
    const { rerender } = render(
      <WhatChanged projectKey={null} feed={feedOf(AGENT_SESSION)} onOpen={vi.fn()} />,
    );
    expect(within(sessions()[0]).getByRole("button")).toHaveTextContent("KapiMart");
    rerender(<WhatChanged projectKey="kapimart" feed={feedOf(AGENT_SESSION)} onOpen={vi.fn()} />);
    expect(sessions()[0]).not.toHaveTextContent("KapiMart");
  });

  it("names the project of each rule in a day that spans projects", () => {
    const note = (id: string, project_name: string) =>
      feedEntry({ id, project_name, subject: { kind: "note", text: `In ${id}` } });
    const day = feedGroup({
      id: "day",
      actor: { kind: "person" },
      project_key: undefined,
      project_name: undefined,
      entries: [note("a", "Fernwell"), note("b", "Handbook")],
    });
    render(<WhatChanged projectKey={null} feed={feedOf(day)} onOpen={vi.fn()} />);
    const rows = document.querySelectorAll("[data-slot='what-changed-entry']");
    expect(rows[0]).toHaveTextContent(/Fernwell$/);
    expect(rows[1]).toHaveTextContent(/Handbook$/);
  });

  it("offers Activity as long as it lists something", () => {
    const { rerender } = render(
      <WhatChanged projectKey="kapimart" feed={feedOf(COUNTED)} onOpen={vi.fn()} />,
    );
    expect(screen.getByText("Nothing has changed yet")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All activity" })).toBeInTheDocument();
    rerender(<WhatChanged projectKey="kapimart" feed={EMPTY_FEED} onOpen={vi.fn()} />);
    expect(screen.queryByRole("button", { name: "All activity" })).not.toBeInTheDocument();
  });

  it("says why it could not be read", () => {
    render(<WhatChanged projectKey={undefined} error={new Error("locked")} onOpen={vi.fn()} />);
    expect(screen.getByText("What changed could not be read")).toBeInTheDocument();
  });
});
