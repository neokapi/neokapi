// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import {
  DecideScreen,
  KeptRulesScreen,
  OverviewScreen,
  QuestionScreen,
  ReaderScreen,
} from "../screens";
import { GROUP_ABOVE } from "../KeptRulesView";
import type { ProjectScreensPort } from "../port";
import type { RuleDecideResult } from "../types";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
  VOICE_DECISION,
  VOICE_VIEW,
  readKapiMart,
} from "../stories/fixtures";

/** A port with the reads and no action: a read-only preview. */
function readOnly(over: Partial<ProjectScreensPort> = {}): ProjectScreensPort {
  return {
    overviewSummary: async () => MAP_PENDING,
    readerFile: async () => READER_WITH_FIXES,
    decideView: async () => DECIDE_VIEW,
    passage: readKapiMart,
    ...over,
  };
}

describe("the screens over a read-only port", () => {
  it("draw the Overview with no check action", async () => {
    render(<OverviewScreen port={readOnly()} projectName="Fernwell" navigate={vi.fn()} />);
    expect(await screen.findByRole("heading", { name: "Fernwell" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Run on everything" })).toBeNull();
  });

  it("draw the Reader with no Fix", async () => {
    render(<ReaderScreen port={readOnly()} path="docs/billing.md" navigate={vi.fn()} />);
    expect(await screen.findByRole("heading", { name: "docs/billing.md" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Fix/ })).toBeNull();
  });

  it("draw Decide with no Keep, Not a rule or Later", async () => {
    render(<DecideScreen port={readOnly()} keyboard={false} navigate={vi.fn()} />);
    expect(await screen.findByRole("listbox", { name: "Suggestions to decide" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Keep/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Not a rule/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Later/ })).toBeNull();
  });

  it("hide the Overview's Open when the host opens no Reader and previews nothing", async () => {
    render(
      <OverviewScreen
        port={readOnly()}
        projectName="Fernwell"
        navigate={vi.fn()}
        canNavigate={(target) => target.kind !== "reader"}
      />,
    );
    await screen.findByRole("heading", { name: "Fernwell" });
    expect(screen.queryByRole("button", { name: "Open" })).toBeNull();
  });
});

describe("one question of the review queue", () => {
  const press = (key: string) => fireEvent.keyDown(document.body, { key });

  it("records an answer by the queue's keys and says so once it is recorded", async () => {
    let recorded!: () => void;
    const decide = vi.fn(
      () =>
        new Promise<RuleDecideResult>((resolve) => {
          recorded = () => resolve({ answer: "keep", kept: 1, dropped: 0, later: 0 });
        }),
    );
    const port = readOnly({ decide });
    const onAnswered = vi.fn();
    render(
      <QuestionScreen port={port} id={DECIDE_IDS.quickcast} onAnswered={onAnswered} gone="gone" />,
    );
    await screen.findByText("Which spelling should the project use?");
    press("2");
    press("a");
    expect(decide).toHaveBeenCalledWith(DECIDE_IDS.quickcast, "keep", "Quick cast", undefined);
    expect(onAnswered).not.toHaveBeenCalled();
    press("a");
    expect(decide).toHaveBeenCalledTimes(1);
    recorded();
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith("keep"));
  });

  it("stays on the question when the host refuses the answer, with the host's reason", async () => {
    const port = readOnly({ decide: vi.fn().mockRejectedValue(new Error("a reason")) });
    const onAnswered = vi.fn();
    render(
      <QuestionScreen port={port} id={DECIDE_IDS.business} onAnswered={onAnswered} gone="gone" />,
    );
    await screen.findByText("Keep this as a rule?");
    press("r");
    expect(await screen.findByText("The answer was not recorded")).toBeInTheDocument();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("accepts a change to a voice with the revision it showed, and reads it again when refused", async () => {
    const changed = { ...VOICE_DECISION, voice: { ...VOICE_DECISION.voice!, revision: "r2" } };
    const decideView = vi
      .fn()
      .mockResolvedValueOnce(VOICE_VIEW)
      .mockResolvedValue({ ...VOICE_VIEW, decisions: [changed] });
    const decide = vi
      .fn()
      .mockRejectedValueOnce(new Error("the question changed, read it again"))
      .mockResolvedValue({ answer: "keep", kept: 1, dropped: 0, later: 0 });
    const onAnswered = vi.fn();
    render(
      <QuestionScreen
        port={readOnly({ decide, decideView })}
        id={VOICE_DECISION.id!}
        onAnswered={onAnswered}
        gone="gone"
      />,
    );
    await userEvent.click(await screen.findByRole("button", { name: /^Accept/ }));
    const sent = (revision: string) => [VOICE_DECISION.id, "keep", undefined, revision];
    expect(decide).toHaveBeenLastCalledWith(...sent(VOICE_DECISION.voice!.revision));
    expect(await screen.findByText("The answer was not recorded")).toBeInTheDocument();
    await waitFor(() => expect(decideView).toHaveBeenCalledTimes(2));
    press("a");
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith("keep"));
    expect(decide).toHaveBeenLastCalledWith(...sent("r2"));
  });

  it("stays on the question when a teammate's change to it still waits for a reviewer", async () => {
    const mira = { kind: "person", name: "Mira Holt" };
    const decide = vi
      .fn()
      .mockResolvedValue({ answer: "drop", kept: 0, dropped: 1, later: 0, proposed_by: [mira] });
    const onAnswered = vi.fn();
    render(
      <QuestionScreen
        port={readOnly({ decide })}
        id={DECIDE_IDS.business}
        onAnswered={onAnswered}
        gone="gone"
      />,
    );
    await screen.findByText("Keep this as a rule?");
    press("r");
    const note = "Your answer is saved as a suggestion. A reviewer decides.";
    expect(await screen.findByText(note)).toHaveAttribute("role", "status");
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("reads the questions once for a project, and records nothing for later", async () => {
    const decideView = vi.fn(async () => DECIDE_VIEW);
    const port = readOnly({ decideView, decide: vi.fn() });
    const onAnswered = vi.fn();
    const at = (id: string) => (
      <QuestionScreen port={port} id={id} onAnswered={onAnswered} gone="gone" />
    );
    const { rerender } = render(at(DECIDE_IDS.quickcast));
    await screen.findByText("Which spelling should the project use?");
    rerender(at(DECIDE_IDS.business));
    expect(screen.getByText("Keep this as a rule?")).toBeInTheDocument();
    press("l");
    expect(onAnswered).toHaveBeenCalledWith("later");
    expect(port.decide).not.toHaveBeenCalled();
    rerender(at("decided-by-now"));
    expect(screen.getByText("gone")).toBeInTheDocument();
    expect(decideView).toHaveBeenCalledTimes(1);
  });
});

describe("Reader scope", () => {
  it("ignores earlier reads after a newer refresh or a switch to another port", async () => {
    const pending: ((file: typeof READER_WITH_FIXES) => void)[] = [];
    let refresh!: (scope: "reader") => void;
    const port = readOnly({
      readerFile: () => new Promise((resolve) => pending.push(resolve)),
      subscribe: (listener) => {
        refresh = listener;
        return () => {};
      },
    });
    const reader = (current: ProjectScreensPort) => (
      <ReaderScreen port={current} path="same.md" navigate={vi.fn()} />
    );
    const { rerender } = render(reader(port));
    act(() => refresh("reader"));
    await act(async () => pending[1]({ ...READER_WITH_FIXES, path: "fresh.md" }));
    await act(async () => pending[0]({ ...READER_WITH_FIXES, path: "stale.md" }));
    expect(screen.getByRole("heading", { name: "fresh.md" })).toBeInTheDocument();
    act(() => refresh("reader"));
    rerender(reader(readOnly({ readerFile: () => new Promise(() => {}) })));
    expect(screen.queryByRole("heading", { name: "fresh.md" })).toBeNull();
    await act(async () => pending[2](READER_WITH_FIXES));
    expect(screen.queryByRole("heading", { name: READER_WITH_FIXES.path })).toBeNull();
  });
});

describe("the screens over a port that acts", () => {
  it("run the checks and read the Overview again", async () => {
    const overviewSummary = vi.fn(async () => MAP_PENDING);
    const runChecks = vi.fn(async () => {});
    render(
      <OverviewScreen
        port={readOnly({ overviewSummary, runChecks })}
        projectName="Fernwell"
        navigate={vi.fn()}
      />,
    );
    await userEvent.click(await screen.findByRole("button", { name: "Run on everything" }));
    expect(runChecks).toHaveBeenCalled();
    await waitFor(() => expect(overviewSummary).toHaveBeenCalledTimes(2));
  });

  it("record an answer with the id and the form a kept name writes", async () => {
    const decide = vi.fn(async () => ({ answer: "keep" as const, kept: 1, dropped: 0, later: 0 }));
    render(
      <DecideScreen
        port={readOnly({ decide })}
        defaultSelected={`suggested:${DECIDE_IDS.quickcast}`}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    const pane = await screen.findByRole("radiogroup");
    await userEvent.click(within(pane).getAllByRole("radio")[1]);
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    expect(decide).toHaveBeenCalledWith(DECIDE_IDS.quickcast, "keep", "Quick cast", undefined);
  });

  it("accept a change to a voice with the revision it was shown at", async () => {
    const decide = vi.fn(async () => ({ answer: "keep" as const, kept: 1, dropped: 0, later: 0 }));
    render(
      <DecideScreen
        port={readOnly({ decide, decideView: async () => VOICE_VIEW })}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await userEvent.click(await screen.findByRole("button", { name: /^Accept/ }));
    expect(decide).toHaveBeenCalledWith(
      VOICE_DECISION.id,
      "keep",
      undefined,
      VOICE_DECISION.voice!.revision,
    );
  });

  it("read again when the port reports a change", async () => {
    let changed: ((what: "overview" | "reader" | "decide") => void) | undefined;
    const decideView = vi.fn(async () => DECIDE_VIEW);
    render(
      <DecideScreen
        port={readOnly({
          decideView,
          subscribe: (onChange) => {
            changed = onChange;
            return () => {};
          },
        })}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await screen.findByRole("listbox", { name: "Suggestions to decide" });
    act(() => changed?.("overview"));
    act(() => changed?.("decide"));
    await waitFor(() => expect(decideView).toHaveBeenCalledTimes(2));
  });

  it("read the questions again once an answer is recorded, on a port that reports no change", async () => {
    let answered = false;
    const decideView = vi.fn(async () =>
      answered
        ? {
            ...DECIDE_VIEW,
            decisions: DECIDE_VIEW.decisions.slice(1),
            rules: DECIDE_VIEW.rules + 1,
          }
        : DECIDE_VIEW,
    );
    const decide = vi.fn(async () => {
      answered = true;
      return { answer: "keep" as const, kept: 1, dropped: 0, later: 0 };
    });
    const { container } = render(
      <DecideScreen port={readOnly({ decideView, decide })} keyboard={false} navigate={vi.fn()} />,
    );
    await screen.findByRole("listbox", { name: "Suggestions to decide" });
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    await waitFor(() => expect(decideView).toHaveBeenCalledTimes(2));
    await waitFor(() =>
      expect(container.querySelector("[data-slot='decide-counts']")).toHaveTextContent(
        `${DECIDE_VIEW.decisions.length - 1} to decide · ${DECIDE_VIEW.rules + 1} kept`,
      ),
    );
  });
});

describe("Kept by", () => {
  it("lists each kept rule with who kept it, the newest first", async () => {
    render(<KeptRulesScreen port={readOnly({ keptRules: async () => KEPT_RULES })} />);
    const rows = await screen.findAllByRole("listitem");
    expect(rows).toHaveLength(KEPT_RULES.length);
    expect(within(rows[0]).getByText(KEPT_RULES[0].rule)).toBeInTheDocument();
    const by = rows.map((r) => r.querySelector("[data-slot='kept-by']")?.textContent);
    // Each row names its keeper after the keeper's mark, and an assistant's session is in the
    // tooltip of its name.
    expect(by[0]).toMatch(/you$/);
    expect(by[1]).toMatch(/ada$/);
    expect(by[2]).toMatch(/kapi$/);
    expect(by[3]).toMatch(/claude$/);
    expect(within(rows[3]).getByText("claude")).toHaveAttribute("title", "Session s3");
    expect(document.querySelector("[data-slot='kept-group']")).toBeNull();
  });

  it("draws the newest first whatever order the port answers in", async () => {
    render(
      <KeptRulesScreen port={readOnly({ keptRules: async () => [...KEPT_RULES].reverse() })} />,
    );
    const rows = await screen.findAllByRole("listitem");
    expect(within(rows[0]).getByText(KEPT_RULES[0].rule)).toBeInTheDocument();
    expect(within(rows[3]).getByText(KEPT_RULES[3].rule)).toBeInTheDocument();
  });

  it("splits a long list under a heading per kind, each the newest first", async () => {
    const many = Array.from({ length: GROUP_ABOVE + 1 }, (_, i) => ({
      ...KEPT_RULES[i % 2],
      rule: `Rule ${i}`,
      kept_at: new Date(Date.UTC(2026, 9, 1 + i)).toISOString(),
    }));
    render(<KeptRulesScreen port={readOnly({ keptRules: async () => many })} />);
    await screen.findAllByRole("listitem");
    const groups = Array.from(document.querySelectorAll<HTMLElement>("[data-slot='kept-group']"));
    expect(groups.map((g) => g.dataset.kind)).toEqual(["name", "word"]);
    expect(within(groups[0]).getByRole("heading").textContent).toBe("Name6");
    const words = within(groups[1]).getAllByRole("listitem");
    expect(words).toHaveLength(7);
    expect(words[0].textContent).toContain("Rule 12");
    expect(words[6].textContent).toContain("Rule 0");
  });

  it("draws nothing on a port with no keptRules", () => {
    const { container } = render(<KeptRulesScreen port={readOnly()} />);
    expect(container).toBeEmptyDOMElement();
  });
});

describe("Decide on a port that assigns questions", () => {
  const assignedView = {
    ...DECIDE_VIEW,
    decisions: DECIDE_VIEW.decisions.map((d) =>
      d.id === DECIDE_IDS.quickcast
        ? { ...d, assignee: { kind: "person" }, assignee_id: "u-me" }
        : d,
    ),
  };
  const members = [
    { id: "u-me", name: "Ada Holt", me: true },
    { id: "u-mira", name: "Mira Holt" },
  ];

  it("assigns through the port by the question's id and reads the questions again", async () => {
    const assign = vi.fn(async () => {});
    const decideView = vi.fn(async () => assignedView);
    render(
      <DecideScreen
        port={readOnly({ decideView, assign, members: async () => members })}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await screen.findAllByRole("option");
    const picker = await screen.findByRole("combobox", { name: "Assigned to" });
    await userEvent.click(picker);
    await userEvent.click(await screen.findByRole("option", { name: "Mira Holt" }));
    // The first question is the disagreement, assigned under its first side's id.
    expect(assign).toHaveBeenCalledWith(DECIDE_IDS.store, "u-mira");
    await waitFor(() => expect(decideView).toHaveBeenCalledTimes(2));
  });

  it("opens on the questions assigned to the reader once the members are read", async () => {
    let answer: (list: typeof members) => void = () => {};
    render(
      <DecideScreen
        port={readOnly({
          decideView: async () => assignedView,
          assign: async () => {},
          members: () => new Promise((resolve) => (answer = resolve)),
        })}
        assignedToMe
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    // Until the members are read, which questions are the reader's is not known.
    await waitFor(() =>
      expect(document.querySelector("[data-slot='decide-mine-loading']")).not.toBeNull(),
    );
    expect(screen.queryByText("Nothing assigned to you.")).toBeNull();
    expect(screen.getByRole("button", { name: /Assigned to me/ })).toBeDisabled();
    act(() => answer(members));
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(1));
    expect(screen.getAllByRole("option")[0].getAttribute("data-id")).toBe(DECIDE_IDS.quickcast);
    expect(screen.getByRole("button", { name: /Assigned to me/ })).toBeEnabled();
  });

  it("shows every question, the filter off, when the members cannot be read", async () => {
    render(
      <DecideScreen
        port={readOnly({
          decideView: async () => assignedView,
          assign: async () => {},
          members: async () => {
            throw new Error("members unavailable");
          },
        })}
        assignedToMe
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
    const toggle = screen.getByRole("button", { name: /Assigned to me/ });
    expect(toggle).toBeDisabled();
    expect(toggle).toHaveAttribute("aria-pressed", "false");
  });

  it("draws no assignment on a port with no assign", async () => {
    render(
      <DecideScreen
        port={readOnly({ decideView: async () => assignedView })}
        assignedToMe
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await screen.findAllByRole("option");
    expect(document.querySelectorAll("[data-slot='decide-item']")).toHaveLength(4);
    expect(screen.queryByRole("combobox")).toBeNull();
  });
});
