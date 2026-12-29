// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { DecideScreen, KeptRulesScreen, OverviewScreen, QuestionScreen } from "../screens";
import { GROUP_ABOVE } from "../KeptRulesView";
import type { OverviewPort, ProjectScreensPort } from "../port";
import type { RuleDecideResult, RulesDecideView } from "../types";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  FORMS_DECISION,
  FORMS_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
  UNCOUNTED_VIEW,
  VOICE_DECISION,
  VOICE_VIEW,
  WORD_DECISION,
  readKapiMart,
} from "../stories/fixtures";

/** A port with the reads and no action: a read-only preview. */
function readOnly(over: Partial<OverviewPort> = {}): OverviewPort {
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

describe("the counts of the questions, read apart", () => {
  /** A port that asks its questions uncounted, and the counts it was asked for. */
  function counting(over: Partial<ProjectScreensPort> = {}) {
    const asked: {
      signal: AbortSignal;
      answer: (view: RulesDecideView) => void;
      fail: (err: Error) => void;
    }[] = [];
    const passage = vi.fn(readKapiMart);
    const port = readOnly({
      decideView: vi.fn(async () => ({ ...UNCOUNTED_VIEW })),
      decideCounts: (signal) =>
        new Promise((answer, fail) => {
          asked.push({ signal, answer, fail });
        }),
      passage,
      decide: vi.fn(),
      ...over,
    });
    /** The nth count asked for. The page asks after it has drawn the question. */
    const count = async (n: number) => {
      await waitFor(() => expect(asked.length).toBeGreaterThan(n));
      return asked[n];
    };
    return { port, asked, count, passage };
  }
  // The place it was seen in is the first of those a check reports.
  const counted: RulesDecideView = {
    ...DECIDE_VIEW,
    decisions: DECIDE_VIEW.decisions.map((d) => ({
      ...d,
      ...(d.reported ? { reported: { blocks: 3, places: [d.seen_at!] } } : {}),
      options: d.options.map((o) => ({ ...o, reported: { blocks: 4, places: [d.seen_at!] } })),
    })),
  };
  const question = (port: ProjectScreensPort, id: string) => (
    <QuestionScreen port={port} id={id} onAnswered={vi.fn()} gone="gone" />
  );

  it("shows the question and its document first, and leaves the document where it is", async () => {
    const { port, asked, count, passage } = counting();
    render(question(port, DECIDE_IDS.quickcast));
    expect(await screen.findByText("Which spelling should the project use?")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Where it was seen" })).toBeInTheDocument();
    expect(screen.getByText("Counting the blocks this changes…")).toBeInTheDocument();
    await waitFor(() => expect(passage).toHaveBeenCalled());
    await act(async () => {});
    const reads = passage.mock.calls.length;

    const first = await count(0);
    await act(async () => first.answer(counted));
    expect(screen.queryByText("Counting the blocks this changes…")).toBeNull();
    expect(screen.getByText("12 blocks · 5 files")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "What becomes a finding" })).toBeInTheDocument();
    expect(passage).toHaveBeenCalledTimes(reads);
    expect(asked).toHaveLength(1);
  });

  it("picks the side the files use most once it is counted, and leaves a picked one", async () => {
    const { port, count } = counting();
    const most = {
      ...counted,
      decisions: counted.decisions.map((d) =>
        d.kind === "disagreement" ? { ...d, chosen: 1 } : d,
      ),
    };
    const checked = () => screen.getAllByRole("radio").map((r) => r.ariaChecked === "true");
    const { unmount } = render(question(port, DECIDE_IDS.store));
    await screen.findByText("Which one applies?");
    expect(checked()).toEqual([false, false]);
    expect(screen.getByRole("button", { name: /^Keep/ })).toBeDisabled();
    const first = await count(0);
    await act(async () => first.answer(most));
    expect(checked()).toEqual([false, true]);
    expect(screen.getByRole("button", { name: /^Keep/ })).toBeEnabled();
    unmount();

    render(question(port, DECIDE_IDS.store));
    await screen.findByText("Which one applies?");
    fireEvent.keyDown(document.body, { key: "1" });
    const second = await count(1);
    await act(async () => second.answer(most));
    expect(checked()).toEqual([true, false]);
  });

  it("says when the count did not come, and counts again when asked", async () => {
    const { port, count } = counting();
    render(question(port, DECIDE_IDS.business));
    await screen.findByText("Counting the blocks this changes…");
    const first = await count(0);
    await act(async () => first.fail(new Error("no answer")));
    expect(screen.getByText(/number of blocks is unknown/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Keep/ })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Count again" }));
    const second = await count(1);
    await act(async () => second.answer(counted));
    expect(screen.getByText(WORD_DECISION.consequence!)).toBeInTheDocument();
  });

  it("ends the count when the reader leaves", async () => {
    const { port, asked } = counting();
    const { unmount } = render(question(port, DECIDE_IDS.business));
    await waitFor(() => expect(asked).toHaveLength(1));
    expect(asked[0].signal.aborted).toBe(false);
    unmount();
    expect(asked[0].signal.aborted).toBe(true);
  });

  it("keeps the counts on screen while they are read again after an answer", async () => {
    let answered!: () => void;
    const decide = vi.fn(
      () =>
        new Promise<RuleDecideResult>((resolve) => {
          answered = () => resolve({ answer: "keep", kept: 1, dropped: 0, later: 0 });
        }),
    );
    const { port, asked, count } = counting({ decide });
    render(
      <DecideScreen
        port={port}
        defaultSelected={`suggested:${DECIDE_IDS.quickcast}`}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    const rows = () =>
      within(screen.getByRole("listbox", { name: "Suggestions to decide" })).getAllByRole("option");
    await userEvent.click(await screen.findByRole("button", { name: /^Keep/ }));
    const left = DECIDE_VIEW.decisions.length - 1;
    expect(rows()).toHaveLength(left);
    // The counts come while the answer is being recorded: it stays answered.
    const first = await count(0);
    await act(async () => first.answer(counted));
    expect(rows()).toHaveLength(left);
    expect(screen.getByText(WORD_DECISION.consequence!)).toBeInTheDocument();
    await act(async () => answered());
    await waitFor(() => expect(asked).toHaveLength(2));
    expect(screen.getByText(WORD_DECISION.consequence!)).toBeInTheDocument();
  });

  it("reads what a keep without a form does, once, and records the forms left in", async () => {
    const [plans] = FORMS_DECISION.also!.forms;
    const decide = vi.fn(async () => ({ answer: "keep" as const, kept: 1, dropped: 0, later: 0 }));
    const decideConsequence = vi.fn(async () => ({ consequence: "Four blocks." }));
    const decideView = async () => FORMS_VIEW;
    render(question(readOnly({ decide, decideConsequence, decideView }), DECIDE_IDS.plan));
    const leaveOut = async () =>
      userEvent.click(await screen.findByRole("button", { name: "Leave out tiers" }));
    await leaveOut();
    expect(await screen.findByText("Four blocks.")).toBeInTheDocument();
    expect(decideConsequence).toHaveBeenCalledWith({
      id: DECIDE_IDS.plan,
      form: "",
      word_forms: [plans],
    });
    await userEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(screen.getByText("tiers → packages")).toBeInTheDocument();
    await leaveOut();
    expect(screen.getByText("Four blocks.")).toBeInTheDocument();
    expect(decideConsequence).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    expect(decide).toHaveBeenCalledWith(DECIDE_IDS.plan, "keep", undefined, undefined, {
      word_forms: [plans],
      exact: true,
    });
  });

  it("says that a typed form is being counted, and when it could not be", async () => {
    let fail!: (err: Error) => void;
    const decideConsequence = vi.fn(() => new Promise<never>((_, reject) => (fail = reject)));
    render(question(readOnly({ decide: vi.fn(), decideConsequence }), DECIDE_IDS.quickcast));
    await userEvent.type(await screen.findByLabelText("Form to write"), "Quick-cast");
    expect(screen.getByText("Counting the blocks this changes…")).toBeInTheDocument();
    await waitFor(() => expect(decideConsequence).toHaveBeenCalled());
    await act(async () => fail(new Error("no answer")));
    expect(screen.getByText(/number of blocks is unknown/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Keep/ })).toBeEnabled();
  });
});

describe("the screens over a port that acts", () => {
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

  it("draw no questions read before an answer was recorded", async () => {
    const rest = { ...DECIDE_VIEW, decisions: DECIDE_VIEW.decisions.slice(1) };
    const pending: ((view: typeof DECIDE_VIEW) => void)[] = [];
    let changed!: (what: "decide") => void;
    let recorded!: () => void;
    const decide = () =>
      new Promise<{ answer: "keep"; kept: number; dropped: number; later: number }>((resolve) => {
        recorded = () => resolve({ answer: "keep", kept: 1, dropped: 0, later: 0 });
      });
    render(
      <DecideScreen
        port={readOnly({
          decideView: () => new Promise((resolve) => void pending.push(resolve)),
          decide,
          subscribe: (onChange) => {
            changed = onChange;
            return () => {};
          },
        })}
        keyboard={false}
        navigate={vi.fn()}
      />,
    );
    await act(async () => pending[0](DECIDE_VIEW));
    const list = () => within(screen.getByRole("listbox", { name: "Suggestions to decide" }));
    const first = list().getAllByRole("option")[0].textContent!;
    const shown = list().getAllByRole("option").length;

    // A read starts, and the answer is recorded while it runs.
    act(() => changed("decide"));
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    await act(async () => recorded());
    expect(list().getAllByRole("option")).toHaveLength(shown - 1);
    expect(pending).toHaveLength(2);
    await act(async () => pending[1]({ ...DECIDE_VIEW }));
    expect(list().getAllByRole("option")).toHaveLength(shown - 1);
    expect(list().getAllByRole("option")[0].textContent).not.toBe(first);
    expect(pending).toHaveLength(3);
    await act(async () => pending[2](rest));
    expect(list().getAllByRole("option")).toHaveLength(shown - 1);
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
