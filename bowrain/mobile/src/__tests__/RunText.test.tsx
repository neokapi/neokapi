import type { Run } from "@neokapi/kapi-format";
import { render, screen } from "@testing-library/react-native";

import { toSegments } from "../components/RunEditor";
import { RunText } from "../components/RunText";

const name: Run = { ph: { id: "1", type: "x-var", data: "{{name}}", equiv: "{{name}}" } };

/** Characters that only markup or a code's native data would put on screen. */
const CODED = /[<>{}=]/;

describe("RunText", () => {
  it("draws a {{name}} placeholder as a chip with the variable's name", async () => {
    await render(<RunText runs={[{ text: "Hello, " }, name, { text: "!" }]} testID="runs" />);
    const chips = screen.getAllByTestId("run-chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]).toHaveTextContent("name");
    expect(screen.getByTestId("runs")).toHaveTextContent("Hello, name!");
  });

  it("reads a character reference as its character", async () => {
    const dash: Run = {
      ph: { id: "1", type: "code:entity", subType: "html:entity", data: "&mdash;", equiv: "" },
    };
    await render(<RunText runs={[{ text: "Fast " }, dash, { text: " and safe" }]} testID="runs" />);
    expect(screen.queryByTestId("run-chip")).toBeNull();
    expect(screen.getByTestId("runs")).toHaveTextContent("Fast \u2014 and safe");
  });

  it("draws a paired code as styled text with no tags, and every plural form", async () => {
    const runs: Run[] = [
      { pcOpen: { id: "b", type: "bold", data: "<b>", equiv: "b" } },
      { text: "Saved" },
      { pcClose: { id: "b", type: "bold", data: "</b>" } },
      { text: " " },
      {
        plural: {
          pivot: "count",
          forms: { one: [{ text: "one file" }], other: [{ text: "many files" }] },
        },
      },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    expect(screen.getAllByTestId("run-chip")).toHaveLength(1);
    expect(screen.getByTestId("runs")).toHaveTextContent(/^Saved count/);
    expect(screen.getByTestId("runs")).toHaveTextContent(/one: one file/);
    expect(screen.getByTestId("runs")).toHaveTextContent(/other: many files/);
  });

  it("never shows coded text: the React extractor's <span>{serverURL}</span>", async () => {
    const runs: Run[] = [
      { text: "Bowrain needs to reach " },
      {
        pcOpen: {
          id: "0",
          type: "jsx:element",
          subType: "span",
          data: '<span className="x">',
          equiv: "=m0",
        },
      },
      { ph: { id: "1", type: "jsx:var", data: "{serverURL}", equiv: "serverURL" } },
      { pcClose: { id: "0", type: "jsx:element", subType: "span", data: "</span>", equiv: "=m0" } },
      { text: " to load your workspace." },
      { ph: { id: "2", type: "jsx:node", data: "{open && <Link/>}", equiv: "=m2" } },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    expect(screen.getByTestId("runs")).toHaveTextContent(
      "Bowrain needs to reach serverURL to load your workspace.content",
    );
    expect(screen.getByTestId("runs")).not.toHaveTextContent(CODED);
  });

  it("locks the same codes in the editor, drawn the same way", async () => {
    const runs: Run[] = [
      { text: "Read " },
      { pcOpen: { id: "1", type: "link:hyperlink", data: "[", equiv: "", disp: "[l]" } },
      { text: "the guide" },
      { pcClose: { id: "1", type: "link:hyperlink", data: "](u)" } },
      { ph: { id: "2", type: "struct:break", data: "<br/>", equiv: "\n", disp: "[br]" } },
    ];
    const locked = toSegments(runs).flatMap((s) => (s.kind === "locked" ? [s.display] : []));
    expect(locked.map((d) => [d.role, d.kind, d.name])).toEqual([
      ["open", "link", "l"],
      ["close", "link", "l"],
      ["placeholder", "break", undefined],
    ]);
  });

  // The ListCapRow draft: the model wrote <x id="1"/> where the placeholder's
  // tag is <x id="1/"/>, and each became an opening with no closing. Each is a
  // code of its own, and no text after it is marked as inside a pair.
  it("draws an opening with no closing as a code and marks no text after it", async () => {
    const runs: Run[] = [
      { text: "Viser de første " },
      { pcOpen: { id: "1", type: "", data: "", equiv: "" } },
      { text: " av " },
      { pcOpen: { id: "2", type: "", data: "", equiv: "" } },
      { text: "\n\nWait, let me re-check." },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    expect(screen.getAllByTestId("run-chip")).toHaveLength(2);
    expect(screen.queryAllByTestId("run-in-pair")).toHaveLength(0);
    expect(JSON.stringify(screen.toJSON())).not.toContain("decoration-dotted");
  });

  it("marks the words of a matched pair only, never its spaces or line breaks", async () => {
    const runs: Run[] = [
      { text: "Read " },
      { pcOpen: { id: "1", type: "link:hyperlink", data: "<a>", equiv: "" } },
      { text: "the guide\nnow " },
      { pcClose: { id: "1", type: "link:hyperlink", data: "</a>" } },
      { text: "please" },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    const marked = screen.getAllByTestId("run-in-pair").map((n) => n.props.children);
    expect(marked).toEqual(["the", "guide", "now"]);
    expect(JSON.stringify(screen.toJSON())).toContain("decoration-dotted");
    expect(screen.getByTestId("runs")).toHaveTextContent("Read the guide now please");
  });

  it("ends the line at a line-break code", async () => {
    const runs: Run[] = [
      { text: "First" },
      { ph: { id: "1", type: "struct:break", data: "<br/>", equiv: "\n" } },
      { text: "Second" },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    // Second starts a line, and nothing is drawn for the break itself.
    expect(screen.queryByTestId("run-chip")).toBeNull();
    const tree = JSON.stringify(screen.toJSON());
    expect(tree).toMatch(/"First".*"\\n".*"Second"/s);
  });

  it("shows the number a Word field gives and nothing for the codes around it", async () => {
    const field = (id: string, markup: string): Run => ({
      ph: {
        id,
        type: "struct:field",
        subType: "openxml:fldChar",
        data: `<w:r>${markup}</w:r>`,
        equiv: "",
      },
    });
    const runs: Run[] = [
      { ph: { id: "0", type: "struct:bookmark", data: '<w:bookmarkStart w:id="1"/>', equiv: "" } },
      { text: "Figure " },
      field("1", '<w:fldChar w:fldCharType="begin"/>'),
      field("2", "<w:instrText> SEQ Figure </w:instrText>"),
      field("3", '<w:fldChar w:fldCharType="separate"/>'),
      field("4", "<w:t>1</w:t>"),
      field("5", '<w:fldChar w:fldCharType="end"/>'),
      { text: ": Costs per month" },
      { ph: { id: "6", type: "struct:break", data: "<w:br/>", equiv: "\n" } },
    ];
    await render(<RunText runs={runs} testID="runs" />);
    expect(screen.getByTestId("runs")).toHaveTextContent("Figure 1: Costs per month");
    expect(screen.queryByTestId("run-chip")).toBeNull();
  });
});
