import { describe, it, expect } from "vite-plus/test";
import type { CheckIssue } from "../../types/api";
import {
  missedBars,
  uncheckedBars,
  verdictDetail,
  verdictLabel,
  verdictOf,
  type Judged,
} from "./verdict";

const issue = (severity: CheckIssue["severity"]): CheckIssue => ({
  type: "placeholders",
  severity,
  message: "…",
});
const judged = (over: Partial<Judged> = {}): Judged => ({
  issues: [],
  termCompliance: "compliant",
  ...over,
});

describe("the verdict on a waiting translation", () => {
  // The cases of shipstate.blockApproveBlocker, in the order it applies them.
  it.each<[string, Partial<Judged>, ReturnType<typeof verdictOf>, string[], string[]]>([
    ["every bar checked and clear", {}, "passing", [], []],
    [
      "a finding that is an error",
      { issues: [issue("error"), issue("warning")] },
      "failing",
      ["checks"],
      [],
    ],
    ["warnings alone", { issues: [issue("warning")] }, "passing", [], []],
    ["a term rule broken", { termCompliance: "violation" }, "failing", ["terms"], []],
    ["terms not checked", { termCompliance: "" }, "not_checked", [], ["terms"]],
    ["a score below the bar", { voiceScore: 62, voiceBar: 90 }, "failing", ["voice"], []],
    ["a score at the bar", { voiceScore: 90, voiceBar: 90 }, "passing", [], []],
    ["no score for the bar", { voiceBar: 90 }, "not_checked", [], ["voice"]],
    ["terms that govern nothing", { termCompliance: "not_governed" }, "passing", [], []],
    [
      "both bars with no result",
      { termCompliance: "", voiceBar: 80 },
      "not_checked",
      [],
      ["terms", "voice"],
    ],
    [
      "a failing check with terms not checked",
      { issues: [issue("error")], termCompliance: "" },
      "failing",
      ["checks"],
      ["terms"],
    ],
    [
      "every bar missed",
      { issues: [issue("error")], termCompliance: "violation", voiceScore: 10, voiceBar: 80 },
      "failing",
      ["checks", "terms", "voice"],
      [],
    ],
  ])("%s", (_name, over, verdict, missed, unchecked) => {
    const j = judged(over);
    expect(verdictOf(j)).toBe(verdict);
    expect(missedBars(j)).toEqual(missed);
    expect(uncheckedBars(j)).toEqual(unchecked);
  });

  it("names the bars it turns on", () => {
    expect(verdictLabel(judged())).toBe("Passes every check");
    expect(verdictLabel(judged(), 2)).toBe("2 findings");
    expect(verdictLabel(judged({ termCompliance: "", voiceBar: 80 }))).toBe(
      "Not checked: terms, voice",
    );
    expect(
      verdictLabel(judged({ issues: [issue("error")], termCompliance: "", voiceBar: 80 })),
    ).toBe("Fails: checks");
  });

  it("says which bars govern nothing in the language", () => {
    expect(verdictDetail(judged({ termCompliance: "not_governed" }))).toBe(
      "No terms apply to this language. No voice profile applies to this language.",
    );
    expect(verdictDetail(judged({ voiceBar: 80 }))).toBeUndefined();
  });
});
