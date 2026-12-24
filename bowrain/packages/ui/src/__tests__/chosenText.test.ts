import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";
import { chosenText } from "../components/review/chosenText";

// A place in its document, with a code in its source and a neighbour below it.
const PAGE = `
  <div id="root">
    <p data-passage-unit="b1" data-passage-place>
      <span data-passage-side="edition">Hei, <b>verden</b></span>
      <span data-passage-side="source">Hello <span data-inline-code>name</span>, my world</span>
    </p>
    <p data-passage-unit="b2"><span data-passage-side="source">The next text</span></p>
    <button>Approve</button>
  </div>`;

const at = (selector: string) => document.querySelector(selector)!;

function choose(from: [Node, number], to: [Node, number]) {
  const range = document.createRange();
  range.setStart(...from);
  range.setEnd(...to);
  getSelection()!.removeAllRanges();
  getSelection()!.addRange(range);
  return chosenText(at("#root"));
}

describe("the words chosen at a place", () => {
  beforeEach(() => {
    document.body.innerHTML = PAGE;
  });
  afterEach(() => {
    getSelection()!.removeAllRanges();
    document.body.innerHTML = "";
  });

  const source = () => at("[data-passage-place] [data-passage-side=source]");
  const edition = () => at("[data-passage-side=edition]");

  it("are the words, with the side they are on", () => {
    expect(choose([source().firstChild!, 0], [source().firstChild!, 5])).toEqual({
      side: "source",
      words: "Hello",
    });
    expect(choose([edition().firstChild!, 0], [at("b").firstChild!, 6])).toEqual({
      side: "edition",
      words: "Hei, verden",
    });
  });

  it("leave out the codes among them", () => {
    expect(choose([source(), 0], [source(), source().childNodes.length])).toEqual({
      side: "source",
      words: "Hello , my world",
    });
  });

  it("are none in the text around the place, across two texts, or outside a text", () => {
    const next = at("[data-passage-unit=b2] span").firstChild!;
    expect(choose([next, 0], [next, 3])).toBeUndefined();
    expect(choose([edition().firstChild!, 0], [source().firstChild!, 5])).toBeUndefined();
    const button = at("button").firstChild!;
    expect(choose([button, 0], [button, 7])).toBeUndefined();
  });

  it("are none while nothing is selected", () => {
    expect(chosenText(at("#root"))).toBeUndefined();
    expect(choose([source().firstChild!, 2], [source().firstChild!, 2])).toBeUndefined();
    expect(chosenText(null)).toBeUndefined();
  });
});
