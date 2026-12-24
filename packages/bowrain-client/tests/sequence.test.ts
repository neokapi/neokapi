import { describe, expect, it } from "vite-plus/test";
import { commonPairs } from "../src";

const words = (text: string) => text.split(" ");
/** The elements the pairs name, once each side agrees on them. */
const shared = (a: string[], b: string[]) =>
  commonPairs(a, b).map(([i, j]) => {
    expect(a[i]).toBe(b[j]);
    return a[i];
  });

describe("commonPairs", () => {
  it.each([
    ["nothing", "", "", ""],
    ["one side empty", "a b", "", ""],
    ["all of two equal ones", "a b a", "a b a", "a b a"],
    ["the ends around a change", "a b c d", "a x d", "a d"],
    ["what an insertion moved", "b c", "a b c", "b c"],
    ["an element that repeats, once", "a a", "a", "a"],
    ["the most there is in one order", "a x b y c", "c a b", "a b"],
    ["nothing of two that differ throughout", "a b", "c d", ""],
  ])("finds %s", (_, a, b, want) => {
    const of = (text: string) => (text ? words(text) : []);
    expect(shared(of(a), of(b))).toEqual(of(want));
  });

  it("keeps both sides in order", () => {
    const pairs = commonPairs(words("a b c a b d"), words("b a c b d a"));
    for (let n = 1; n < pairs.length; n++) {
      expect(pairs[n][0]).toBeGreaterThan(pairs[n - 1][0]);
      expect(pairs[n][1]).toBeGreaterThan(pairs[n - 1][1]);
    }
  });

  it("compares two very long ones by their ends alone", () => {
    const long = (middle: string) => [
      "start",
      ...Array.from({ length: 5000 }, (_, i) => `${middle}${i}`),
      "shared",
      ...Array.from({ length: 5000 }, (_, i) => `${middle}-${i}`),
      "end",
    ];
    expect(shared(long("a"), long("b"))).toEqual(["start", "end"]);
  });
});
