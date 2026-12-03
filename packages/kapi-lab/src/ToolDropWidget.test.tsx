// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vite-plus/test";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import ToolDropWidget, { commandLine, parseStatsStat } from "./ToolDropWidget";
import PseudoTranslateWidget from "./PseudoTranslateWidget";
import StatsWidget from "./StatsWidget";
import SearchReplaceWidget, { buildSearchReplaceRecipe } from "./SearchReplaceWidget";

// vite-plus does not auto-clean the DOM between tests, so unmount each render to
// keep getByText queries scoped to a single widget instance.
afterEach(cleanup);

// ── buildSearchReplaceRecipe ─────────────────────────────────────────────────

describe("buildSearchReplaceRecipe", () => {
  it("emits a one-step lab flow carrying the pair as JSON in the config", () => {
    const recipe = buildSearchReplaceRecipe("color", "colour", false);
    expect(recipe).toContain("version: v1");
    expect(recipe).toContain("  lab:");
    expect(recipe).toContain("    steps:");
    expect(recipe).toContain("      - tool: search-replace");
    expect(recipe).toContain("        config:");
    expect(recipe).toContain("pairs:");
    // The pair appears as JSON with the engine's JSON field names.
    expect(recipe).toContain('"search":"color"');
    expect(recipe).toContain('"replace":"colour"');
    expect(recipe).toContain('"is_regex":false');
    expect(recipe).toContain("source: true");
    expect(recipe).toContain("target: false");
    expect(recipe).toContain("regex: false");
  });

  it("sets regex true when regex mode is on", () => {
    const recipe = buildSearchReplaceRecipe("colou?r", "color", true);
    expect(recipe).toContain('"is_regex":true');
    expect(recipe).toContain("regex: true");
  });

  it("JSON-escapes find/replace strings so quotes survive", () => {
    const recipe = buildSearchReplaceRecipe('say "hi"', "say bye", false);
    expect(recipe).toContain('say \\"hi\\"');
  });
});

// ── parseStatsStat ───────────────────────────────────────────────────────────

describe("parseStatsStat", () => {
  const json = JSON.stringify({
    files: [{ file: "/project/messages.json", blocks: 4, words: 12, characters: 61 }],
    total: { blocks: 4, translatable: 4, words: 12, characters: 61 },
  });

  it("parses kapi inspect --stats --json into blocks/words/characters cards", () => {
    const cards = parseStatsStat(json);
    expect(cards.map((c) => c.label)).toEqual(["Blocks", "Words", "Characters"]);
    expect(cards[0].value).toBe("4");
    expect(cards[1].value).toBe("12");
    expect(cards[2].value).toBe("61");
  });

  it("strips ANSI colour codes the wasm build emits (CLICOLOR_FORCE=1)", () => {
    // Wrap keys/values in CSI sequences like the browser build does.
    const esc = String.fromCharCode(27); // ESC
    const colorized = json
      .replace(/"total"/, `${esc}[1;34m"total"${esc}[0m`)
      .replace(/12/g, `${esc}[33m12${esc}[0m`);
    const cards = parseStatsStat(colorized);
    expect(cards.length).toBe(3);
    expect(cards[1].value).toBe("12");
  });

  it("returns no cards for unparseable output", () => {
    expect(parseStatsStat("not json")).toEqual([]);
  });
});

// ── The command line the reader sees ────────────────────────────────────────

describe("commandLine", () => {
  it("shows the widget's own paths under the names the reader knows", () => {
    const line = commandLine(
      ["pseudo-translate", "/project/r1-messages.json", "-o", "/project/r1-out-messages.json"],
      {
        "/project/r1-messages.json": "messages.json",
        "/project/r1-out-messages.json": "out/messages.json",
      },
    );
    expect(line).toBe("kapi pseudo-translate messages.json -o out/messages.json");
  });

  it("quotes an argument a shell would need quoted", () => {
    expect(commandLine(["ksed", "s/a b/c/"], {})).toBe("kapi ksed 's/a b/c/'");
  });
});

// ── Idle render (assets=null → no WASM boot) ─────────────────────────────────

describe("ToolDropWidget (idle)", () => {
  // The lab gates work behind the shared zero-shift GateOverlay: the body is
  // laid out from the start and the labeled primary action ("Run in your
  // browser") covers it until the engine is ready. assets=null keeps the
  // engine un-booted, so we exercise the rendered body without WASM.

  it("gates the widget behind an explicit Run action", () => {
    render(
      <ToolDropWidget
        assets={null}
        tool="pseudo-translate"
        buildArgv={(i, o) => ["pseudo-translate", i, "-o", o]}
        autoRun={false}
      />,
    );
    expect(screen.getByRole("button", { name: /run in your browser/i })).toBeTruthy();
  });

  it("renders the drop-zone and sample chips, without booting WASM", () => {
    render(
      <ToolDropWidget
        assets={null}
        tool="pseudo-translate"
        buildArgv={(i, o) => ["pseudo-translate", i, "-o", o]}
        autoRun={false}
      />,
    );
    expect(screen.getByText(/Drop or choose a file/i)).toBeTruthy();
    expect(screen.getByText(/Try a sample/i)).toBeTruthy();
    // Both hero samples are offered as chips. "messages.json" also appears in the
    // header (it is the default input), so use getAllByText for it.
    expect(screen.getAllByText("messages.json").length).toBeGreaterThan(0);
    expect(screen.getByText("welcome.docx")).toBeTruthy();
  });

  it("honours sampleIds to restrict the offered chips", () => {
    render(
      <ToolDropWidget
        assets={null}
        tool="stats"
        buildArgv={(i) => ["inspect", "--stats", i, "--json"]}
        sampleIds={["json"]}
        render="stat"
        autoRun={false}
      />,
    );
    expect(screen.getAllByText("messages.json").length).toBeGreaterThan(0);
    expect(screen.queryByText("welcome.docx")).toBeNull();
  });
});

// ── Variants render at idle ──────────────────────────────────────────────────

describe("per-tool variants (idle)", () => {
  const pressRun = () =>
    fireEvent.click(screen.getByRole("button", { name: /run in your browser/i }));

  it("PseudoTranslateWidget renders after Run", () => {
    render(<PseudoTranslateWidget assets={null} />);
    pressRun();
    expect(screen.getByText(/Try a sample/i)).toBeTruthy();
  });

  it("StatsWidget renders after Run, showing the command it will run", () => {
    render(<StatsWidget assets={null} />);
    pressRun();
    expect(screen.getByText(/Try a sample/i)).toBeTruthy();
    expect(screen.getByText(/kapi inspect --stats messages\.json/)).toBeTruthy();
  });

  it("SearchReplaceWidget renders find/replace inputs and a regex toggle", () => {
    render(<SearchReplaceWidget assets={null} />);
    expect(screen.getByText("Find")).toBeTruthy();
    expect(screen.getByText("Replace")).toBeTruthy();
    expect(screen.getByText("Regex")).toBeTruthy();
    // Seeded with the US→British default.
    expect(screen.getByDisplayValue("color")).toBeTruthy();
    expect(screen.getByDisplayValue("colour")).toBeTruthy();
  });
});
