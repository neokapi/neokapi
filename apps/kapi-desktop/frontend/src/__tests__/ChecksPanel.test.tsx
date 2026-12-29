import { fireEvent, holdKey, render, screen, startPress, waitFor, within } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect } from "vite-plus/test";
import { ErrorProvider } from "../components/ErrorBanner";
import { ChecksPanel } from "../components/ChecksPanel";
import type { CheckRunResult } from "../types/api";
import { MemoryChanges } from "../stories/memoryChanges";

/** The source block the fixable finding sits on, as the change service reads it. */
function sourceBlocks(text = "Please utilize the dashboard") {
  return new MemoryChanges([{ doc: "src/locales/en.json", block: "greeting", text }]);
}
const REV = sourceBlocks().rev({ text: "Please utilize the dashboard" });

const FAILING: CheckRunResult = {
  pass: false,
  verdict: "failed",
  score: 64,
  files: [
    {
      path: "src/locales/en.json",
      doc: "src/locales/en.json",
      findings: [
        {
          category: "do-not-translate",
          fails: true,
          message: 'Do-not-translate term "Acme Cloud" is missing from the de target',
          suggestion: 'Keep "Acme Cloud" verbatim in the target',
          original_text: "Acme Cloud",
          block_id: "blk-1",
          field: "target",
        },
        {
          category: "vocabulary",
          fails: true,
          message: 'Forbidden term "utilize" found',
          suggestion: 'Use "use" instead',
          original_text: "utilize",
          replacement: "use",
          block_id: "blk-2",
          field: "source",
          fix: JSON.stringify({
            op: "replace_text",
            at: { doc: "src/locales/en.json", block: "greeting" },
            if_match: REV,
            edits: [
              { range: { start: { run: 0, offset: 7 }, end: { run: 0, offset: 14 } }, text: "use" },
            ],
          }),
        },
      ],
    },
  ],
};

const PASSING: CheckRunResult = {
  pass: true,
  verdict: "passed",
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

const NOTHING_TO_CHECK: CheckRunResult = {
  pass: false,
  verdict: "did_not_run",
  did_not_run_cause: "nothing_to_check",
  did_not_run: ["no content blocks were checked"],
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

const CHECKER_INVALID: CheckRunResult = {
  pass: false,
  verdict: "did_not_run",
  did_not_run_cause: "checker_invalid",
  did_not_run: ["placeholder reported no finding on its canary on src/locales/en.json (de)"],
  score: 100,
  files: [{ path: "src/locales/en.json", doc: "src/locales/en.json", findings: [] }],
};

const PASSING_WITH_WARNINGS: CheckRunResult = {
  ...PASSING,
  warnings: [
    {
      code: "voice.unknown_key",
      message:
        'unknown key "preffered_terms" (line 7) is ignored when the profile loads; check its spelling and the section it is under',
      source: ".kapi/voice.yaml",
      key: "vocabulary.preffered_terms",
    },
  ],
};

/** The rows of the list, in its order. */
const rows = () => screen.getAllByTestId("finding-row");

function renderPanel(props: Partial<React.ComponentProps<typeof ChecksPanel>> = {}) {
  return render(
    <ErrorProvider>
      <ChecksPanel tabID="t1" {...props} />
    </ErrorProvider>,
  );
}

describe("ChecksPanel", () => {
  it("renders the panel title and run action", () => {
    renderPanel();
    expect(screen.getByText("Checks")).toBeInTheDocument();
    // Idle state shows the header action plus an empty-state prompt; both are
    // "Run checks" buttons.
    expect(screen.getAllByRole("button", { name: /Run checks/i }).length).toBeGreaterThanOrEqual(1);
  });

  it("renders score and verdict for a failing run", () => {
    renderPanel({ result: FAILING });
    const verdict = screen.getByTestId("check-verdict");
    expect(verdict).toHaveTextContent("Failing");
    expect(verdict).toHaveTextContent("2 findings in 1 file");
    expect(verdict).toHaveTextContent("score 64");
  });

  it("lists each finding with its outcome, its words and what to write", () => {
    renderPanel({ result: FAILING });
    expect(rows()).toHaveLength(2);
    expect(rows()[0]).toHaveTextContent("Acme Cloud");
    expect(rows()[0]).toHaveTextContent(
      'Do-not-translate term "Acme Cloud" is missing from the de target',
    );
    expect(within(rows()[0]).getByRole("img", { name: "Fails" })).toBeInTheDocument();
    expect(rows()[1]).toHaveTextContent("utilize");
    expect(within(rows()[1]).getByRole("img", { name: "change to" })).toBeInTheDocument();
    expect(rows()[1]).toHaveTextContent("use");
  });

  it("shows the text where the words found are only punctuation", async () => {
    const pattern = {
      category: "style",
      check: "voice",
      fails: false,
      message: "Prohibited pattern: Exclamation in prose",
      original_text: "!",
      rule: "!(?:\\s|$)",
      source_runs: [{ text: "Thanks for your order!" }],
    };
    renderPanel({
      result: {
        ...FAILING,
        files: [{ path: "mail/order.html", doc: "mail/order.html", findings: [pattern] }],
      },
    });
    expect(rows()[0]).toHaveTextContent("Thanks for your order!");
    // The expression is no name for a reader; the kind of the rule is.
    expect(screen.getByTestId("finding-rule")).toHaveTextContent("style");
  });

  it("lists a long file in parts, so the next file stays in reach", async () => {
    const many = Array.from({ length: 80 }, (_, i) => ({
      category: "vocabulary",
      fails: true,
      message: `Finding ${i + 1}`,
    }));
    renderPanel({
      result: {
        ...FAILING,
        files: [
          { path: "a.json", doc: "a.json", findings: many },
          {
            path: "b.json",
            doc: "b.json",
            findings: [{ category: "voice", fails: false, message: "Last" }],
          },
        ],
      },
    });
    // The counts are of all of them, and the row says how many it stands for.
    expect(screen.getByTestId("check-verdict")).toHaveTextContent("81 findings in 2 files");
    expect(rows()).toHaveLength(13);
    expect(rows()[12]).toHaveTextContent("Last");
    expect(screen.getByTestId("finding-more")).toHaveTextContent("68");

    await userEvent.click(screen.getByTestId("finding-more"));
    expect(rows()).toHaveLength(63);
    // It goes on to the first of the new ones, by mouse as with the keyboard.
    expect(screen.getByTestId("finding-detail")).toHaveTextContent("Finding 13");
    await userEvent.keyboard("k");
    expect(screen.getByTestId("finding-detail")).toHaveTextContent("Finding 12");
  });

  it("opens on the first finding and reads the one chosen: message, rule, outcome, suggestion", async () => {
    renderPanel({ result: FAILING });
    const detail = () => within(screen.getByTestId("finding-detail"));
    expect(
      detail().getByText('Do-not-translate term "Acme Cloud" is missing from the de target'),
    ).toBeInTheDocument();
    expect(detail().getByTestId("finding-rule")).toHaveTextContent("do-not-translate");

    await userEvent.click(rows()[1]);
    expect(detail().getByText('Forbidden term "utilize" found')).toBeInTheDocument();
    expect(detail().getByTestId("finding-rule")).toHaveTextContent("vocabulary");
    expect(detail().getByTestId("finding-outcome")).toHaveTextContent("Fails");
    expect(detail().getByText('Use "use" instead')).toBeInTheDocument();
  });

  it("moves between the findings with j and k, and applies the fix with f", async () => {
    const changes = sourceBlocks();
    renderPanel({ result: FAILING, changes });
    // The first finding has no fix, so f does nothing there.
    await userEvent.keyboard("f");
    expect(changes.sets).toHaveLength(0);
    await userEvent.keyboard("j");
    expect(rows()[1]).toHaveAttribute("aria-selected", "true");
    await userEvent.keyboard("f");
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    await userEvent.keyboard("k");
    expect(rows()[0]).toHaveAttribute("aria-selected", "true");
  });

  it("fixes nothing with the press that opened the page, or while f is held", async () => {
    const [file] = FAILING.files;
    const result = { ...FAILING, files: [{ ...file, findings: [file.findings[1]] }] };
    const changes = sourceBlocks();
    const arrive = startPress("f");
    renderPanel({ result, changes });
    await arrive();
    await holdKey("f");
    expect(changes.sets).toHaveLength(0);
    await userEvent.keyboard("f");
    await waitFor(() => expect(changes.sets).toHaveLength(1));
  });

  it("goes on to the next finding when the one being read is resolved", () => {
    const three: CheckRunResult = {
      ...FAILING,
      files: [
        {
          path: "src/locales/en.json",
          doc: "src/locales/en.json",
          findings: ["one", "two", "three"].map((message) => ({
            category: "vocabulary",
            fails: true,
            message,
          })),
        },
      ],
    };
    const view = renderPanel({ result: three });
    fireEvent.click(rows()[1]);
    const without = {
      ...three,
      files: three.files.map((f) => ({
        ...f,
        findings: f.findings.filter((x) => x.message !== "two"),
      })),
    };
    view.rerender(
      <ErrorProvider>
        <ChecksPanel tabID="t1" result={without} />
      </ErrorProvider>,
    );
    expect(rows()).toHaveLength(2);
    expect(rows()[1]).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("finding-detail")).toHaveTextContent("three");
  });

  it("places a comment finding on its block and lines", async () => {
    const COMMENT_FINDINGS: CheckRunResult = {
      pass: false,
      verdict: "failed",
      score: 94,
      files: [
        {
          path: "code/parse.go",
          doc: "code/parse.go",
          findings: [
            {
              category: "hygiene",
              fails: false,
              message: 'Content contains a doubled word: "the"',
              block_id: "func/Parse",
              field: "source",
              rule: "hygiene.doubled-word",
              lines: { first: 3, last: 4 },
            },
            {
              category: "voice",
              fails: true,
              message: "Prohibited pattern: Do not leave a FIXME without an owner.",
              block_id: "func/Retry",
              field: "source",
              rule: "voice.style",
              lines: { first: 7, last: 7 },
            },
          ],
        },
      ],
    };
    renderPanel({ result: COMMENT_FINDINGS });
    expect(screen.getByTestId("finding-location")).toHaveTextContent("func/Parse");
    expect(screen.getByTestId("finding-location")).toHaveTextContent("lines 3–4");
    await userEvent.click(rows()[1]);
    expect(screen.getByTestId("finding-location")).toHaveTextContent("func/Retry");
    expect(screen.getByTestId("finding-location")).toHaveTextContent("line 7");
  });

  it("renders a finding's offending text in its own locale's direction", () => {
    const RTL_FINDING: CheckRunResult = {
      pass: false,
      verdict: "failed",
      score: 80,
      files: [
        {
          path: "src/locales/ar.json",
          doc: "src/locales/ar.json",
          findings: [
            {
              category: "do-not-translate",
              fails: true,
              message: 'Do-not-translate term "Acme Cloud" is missing from the ar target',
              original_text: "أكمي كلاود",
              block_id: "blk-1",
              field: "target",
              locale: "ar-EG",
            },
          ],
        },
      ],
    };
    renderPanel({ result: RTL_FINDING });
    const found = within(screen.getByTestId("finding-detail")).getByText("أكمي كلاود");
    expect(found).toHaveAttribute("dir", "rtl");
    expect(found).toHaveAttribute("lang", "ar-EG");
  });

  it("shows an Apply fix button only for findings that carry a fix", async () => {
    renderPanel({ result: FAILING });
    expect(screen.queryByRole("button", { name: /Apply fix/i })).not.toBeInTheDocument();
    await userEvent.click(rows()[1]);
    expect(screen.getByRole("button", { name: /Apply fix/i })).toBeInTheDocument();
  });

  it("sends the finding's fix to the change service as it is", async () => {
    const changes = sourceBlocks();
    renderPanel({ result: FAILING, changes });
    await userEvent.click(rows()[1]);
    await userEvent.click(screen.getByRole("button", { name: /Apply fix/i }));
    await waitFor(() => expect(changes.sets).toHaveLength(1));
    const fix = JSON.parse(FAILING.files[0].findings[1].fix!);
    expect(changes.sets[0].ops).toEqual([fix]);
    expect(screen.queryByTestId("finding-fix-refused")).not.toBeInTheDocument();
  });

  it("asks before applying a fix to text that changed since the check", async () => {
    const changes = sourceBlocks();
    changes.touch("src/locales/en.json", "greeting", "Please do utilize the dashboard");
    renderPanel({ result: FAILING, changes });
    await userEvent.click(rows()[1]);
    await userEvent.click(screen.getByRole("button", { name: /Apply fix/i }));
    const prompt = await screen.findByText("Changed since you opened it");
    expect(prompt).toBeInTheDocument();
    expect(screen.getByText("Please do utilize the dashboard")).toBeInTheDocument();

    // Applied again, the fix finds its words in the text as it stands.
    await userEvent.click(screen.getByRole("button", { name: /Apply the fix to this block/i }));
    await waitFor(() => expect(changes.sets).toHaveLength(2));
    const again = changes.sets[1].ops[0];
    expect(again).toMatchObject({
      op: "replace_text",
      edits: [{ find: "utilize", text: "use" }],
    });
    expect(again.op === "replace_text" && again.if_match).not.toBe(REV);
    await waitFor(() =>
      expect(screen.queryByText("Changed since you opened it")).not.toBeInTheDocument(),
    );
  });

  // The words were found again across a bold span someone added since the
  // check: sent again, the plain-text replacement would delete the bold, so the
  // prompt offers only to keep the current text.
  it("offers no fix over text whose words now have formatting among them", async () => {
    const changes = sourceBlocks();
    changes.touch(
      "src/locales/en.json",
      "greeting",
      'Please util<x id="1"/>ize<x id="/1"/> the dashboard',
    );
    renderPanel({ result: FAILING, changes });
    await userEvent.click(rows()[1]);
    await userEvent.click(screen.getByRole("button", { name: /Apply fix/i }));
    await screen.findByText("Changed since you opened it");
    expect(
      screen.queryByRole("button", { name: /Apply the fix to this block/i }),
    ).not.toBeInTheDocument();
    expect(document.querySelector("[data-slot='stale-prompt-note']")).toHaveTextContent(
      /there is now formatting among them/,
    );
    expect(changes.sets).toHaveLength(1);
  });

  it("renders the all-clear state for a passing run with no findings", () => {
    renderPanel({ result: PASSING });
    expect(screen.getByText("Passing")).toBeInTheDocument();
    expect(screen.getByText(/No findings\. Your content passes all checks\./i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Apply fix/i })).not.toBeInTheDocument();
  });

  it("shows a run with nothing to check as did not run, never as passing", () => {
    renderPanel({ result: NOTHING_TO_CHECK });
    expect(screen.getByText("Did not run")).toBeInTheDocument();
    expect(screen.getAllByText("There was nothing in scope to check.").length).toBeGreaterThan(0);
    expect(screen.getByText("no content blocks were checked")).toBeInTheDocument();
    expect(screen.queryByText("Passing")).not.toBeInTheDocument();
    expect(screen.queryByText(/Your content passes all checks/i)).not.toBeInTheDocument();
    expect(screen.queryByTestId("check-score")).not.toBeInTheDocument();
  });

  it("says that a file holds no text kapi can read", () => {
    renderPanel({
      result: {
        ...NOTHING_TO_CHECK,
        did_not_run: [
          "deck.pptx contains no text kapi can read, only properties such as its title",
        ],
        no_content: [{ path: "deck.pptx", properties: true }],
      },
    });
    expect(screen.getByText("kapi found no text it can read.")).toBeInTheDocument();
    expect(screen.queryByText("There was nothing in scope to check.")).not.toBeInTheDocument();
    expect(screen.getByText(/deck\.pptx contains no text kapi can read/)).toBeInTheDocument();
  });

  it("keeps the plain sentence for an empty file", () => {
    renderPanel({
      result: {
        ...NOTHING_TO_CHECK,
        did_not_run: ["a.md is empty"],
        no_content: [{ path: "a.md", empty: true }],
      },
    });
    expect(screen.getByText("There was nothing in scope to check.")).toBeInTheDocument();
  });

  it("names the files with no text beside a passing run", async () => {
    renderPanel({
      result: {
        ...PASSING,
        no_content: [{ path: "deck.pptx", properties: true }, { path: "b.json" }],
      },
    });
    expect(screen.getByText("Passing")).toBeInTheDocument();
    await userEvent.click(screen.getByText("2 files have no text kapi can read"));
    expect(screen.getByText("deck.pptx")).toBeInTheDocument();
    expect(screen.getByText("only its title and other properties")).toBeInTheDocument();
    expect(screen.getByText("b.json")).toBeInTheDocument();
  });

  it("tells a broken checker apart from nothing to check", () => {
    renderPanel({ result: CHECKER_INVALID });
    expect(screen.getByText("Did not run")).toBeInTheDocument();
    expect(
      screen.getAllByText("A checker failed its canary, so this run's result cannot be trusted.")
        .length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("There was nothing in scope to check.")).not.toBeInTheDocument();
    expect(screen.queryByText("Passing")).not.toBeInTheDocument();
  });

  it("lists configuration warnings apart from the findings and keeps the verdict", async () => {
    renderPanel({ result: PASSING_WITH_WARNINGS });
    expect(screen.getByText("Passing")).toBeInTheDocument();
    expect(screen.getByText(/No findings\. Your content passes all checks\./i)).toBeInTheDocument();
    expect(screen.getByTestId("check-score")).toHaveTextContent("score 100");
    expect(screen.getByText("Configuration warnings")).toBeInTheDocument();
    expect(screen.getAllByTestId("check-warning-row")).toHaveLength(1);
    expect(screen.queryAllByTestId("finding-row")).toHaveLength(0);

    await userEvent.click(screen.getByTestId("check-warning-row"));
    const warning = within(screen.getByTestId("check-warning"));
    expect(warning.getByText("voice.unknown_key")).toBeInTheDocument();
    expect(warning.getByText(".kapi/voice.yaml: vocabulary.preffered_terms")).toBeInTheDocument();
  });

  it("shows no warnings section for a run without warnings", () => {
    renderPanel({ result: FAILING });
    expect(screen.queryByTestId("check-warnings")).not.toBeInTheDocument();
  });

  it("shows the loading state when forceLoading is set", () => {
    renderPanel({ forceLoading: true });
    expect(screen.getByRole("button", { name: /Running\.\.\./i })).toBeInTheDocument();
    // No verdict card while loading.
    expect(screen.queryByText("Passing")).not.toBeInTheDocument();
  });

  it("shows the idle empty state before any run", () => {
    renderPanel();
    expect(screen.getByText("The checks have not run yet.")).toBeInTheDocument();
  });
});
