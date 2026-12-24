import { describe, expect, it } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";
import { versions, type Version } from "./textDifference";

const words = (text: string): Run[] => [{ text }];
const variable = (id: string, data: string): Run => ({
  ph: { id, type: "code:variable", data, equiv: data },
});
const link = (href: string, text: string, id = "1"): Run[] => [
  {
    pcOpen: { id, type: "link:hyperlink", data: `<a href="${href}">`, equiv: "", attrs: { href } },
  },
  { text },
  { pcClose: { id, type: "link:hyperlink", data: "</a>" } },
];

/** The marked stretches of a version, as words. */
function marked({ runs, changed }: Version): string[] {
  const text = Array.from(runs.map((r) => ("text" in r ? r.text : "")).join(""));
  return changed.text.map(({ start, end }) => text.slice(start, end).join(""));
}

describe("the difference between two versions of a text", () => {
  it("marks nothing in two that are the same", () => {
    const same = [...words("Open "), ...link("/plan", "your plan")];
    for (const v of versions(same, structuredClone(same))) {
      expect(v.runs).toEqual(same);
      expect(v.changed).toEqual({ text: [], codes: new Set() });
      expect(v.details).toEqual([]);
    }
  });

  it("marks in each the words the other does not have, as whole stretches", () => {
    const [a, b] = versions(
      words("Each invoice lists every seat on your plan."),
      words("An invoice names the seats of your plan."),
    );
    expect(marked(a)).toEqual(["Each", "lists every seat on"]);
    expect(marked(b)).toEqual(["An", "names the seats of"]);
  });

  it("marks what one has beside the other's whole text", () => {
    const [a, b] = versions(words("Pay."), words("Pay. Then print."));
    expect(marked(a)).toEqual([]);
    expect(marked(b).join("").trim()).toBe("Then print.");
  });

  const reference = (data: string): Run => ({
    ph: { id: "7", type: "code:entity", data, equiv: data },
  });

  it("reads a character reference as the character it stands for", () => {
    const written: Run[] = [{ text: "Pay " }, reference("&mdash;"), { text: " then print." }];
    for (const v of versions(written, words("Pay \u2014 then print."))) {
      expect(v.changed).toEqual({ text: [], codes: new Set() });
      expect(v.details).toEqual([]);
    }
    const [a, b] = versions(written, words("Pay - then print."));
    expect(a.changed).toEqual({ text: [], codes: new Set([0]) });
    expect(marked(b)).toEqual(["-"]);
  });

  it("numbers the codes after a character reference as the text draws them", () => {
    const [a] = versions(
      [reference("&copy;"), { text: " " }, variable("1", "{year}")],
      [reference("&copy;"), { text: " " }, variable("1", "{date}")],
    );
    expect(a.changed.codes).toEqual(new Set([1]));
  });

  it("writes a hidden character out before it compares", () => {
    const [a, b] = versions(words("ten sea\u200bts"), words("ten seats"));
    expect(a.runs).toEqual(words("ten sea\\u200bts"));
    expect(marked(a)).toEqual(["sea\\u200bts"]);
    expect(marked(b)).toEqual(["seats"]);
  });

  it("marks a space that is another kind of space", () => {
    const [a, b] = versions(words("ten\u00a0seats"), words("ten seats"));
    expect(marked(a)).toEqual(["\u00a0"]);
    expect(marked(b)).toEqual([" "]);
  });

  it("marks the text of a link that leads to another page, and names both pages", () => {
    const [a, b] = versions(
      [...words("Open "), ...link("/plan", "your plan"), ...words(" now")],
      [...words("Open "), ...link("/account", "your plan"), ...words(" now")],
    );
    expect(marked(a)).toEqual(["your plan"]);
    expect(marked(b)).toEqual(["your plan"]);
    expect(a.details).toEqual(["/plan"]);
    expect(b.details).toEqual(["/account"]);
  });

  // A Markdown link writes its address in its closing half.
  it("finds the address of a link whose halves differ in one alone", () => {
    const written = (href: string): Run[] => [
      { pcOpen: { id: "1", type: "link:hyperlink", data: "[", equiv: "", attrs: { href } } },
      { text: "your plan" },
      { pcClose: { id: "1", type: "link:hyperlink", data: `](${href})` } },
    ];
    const [a, b] = versions(written("/plan"), written("/account"));
    expect(marked(a)).toEqual(["your plan"]);
    expect([a.details, b.details]).toEqual([["/plan"], ["/account"]]);
  });

  it("marks a pair that no reader can tell apart, and says nothing about it", () => {
    const styled = (data: string): Run[] => [
      { pcOpen: { id: "1", type: "jsx:element", subType: "span", data, equiv: "=m0" } },
      { text: "your plan" },
      { pcClose: { id: "1", type: "jsx:element", subType: "span", data: "</span>" } },
    ];
    const [a, b] = versions(styled('<span className="a">'), styled('<span className="b">'));
    expect([marked(a), marked(b)]).toEqual([["your plan"], ["your plan"]]);
    expect([...a.details, ...b.details]).toEqual([]);
  });

  it("compares a code by what it stands for in the file, whatever its id", () => {
    const text = (id: string): Run[] => [...words("Hi "), variable(id, "{name}"), ...words("!")];
    for (const v of versions(text("1"), text("7"))) {
      expect(v.changed.codes.size).toBe(0);
    }
    const [a, b] = versions(text("1"), [...words("Hi "), variable("1", "{city}"), ...words("!")]);
    expect(a.changed.codes).toEqual(new Set([0]));
    expect(b.changed.codes).toEqual(new Set([0]));
  });

  it("names the variables that are drawn the same, and no other", () => {
    const [a, b] = versions(
      [variable("1", "{name}"), ...words(" ")],
      [variable("1", "{city}"), ...words(" ")],
    );
    expect(a.details).toEqual(["name"]);
    expect(b.details).toEqual(["city"]);
    const [c, d] = versions(
      [variable("1", "{name}"), ...words(" ")],
      [{ ph: { id: "1", type: "struct:break", data: "<br>", equiv: "" } }, ...words(" ")],
    );
    expect(c.changed.codes.size + d.changed.codes.size).toBe(2);
    expect([...c.details, ...d.details]).toEqual([]);
  });

  it("numbers the codes that changed among all of the version", () => {
    const [a, b] = versions(
      [variable("1", "{a}"), ...words(" and "), variable("2", "{b}")],
      [variable("1", "{a}"), ...words(" and "), variable("2", "{c}")],
    );
    expect(a.changed.codes).toEqual(new Set([1]));
    expect(b.changed.codes).toEqual(new Set([1]));
  });
});
