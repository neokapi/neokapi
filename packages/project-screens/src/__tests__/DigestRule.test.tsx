// @vitest-environment jsdom
import { render } from "@testing-library/react";
import { describe, expect, it } from "vite-plus/test";
import { RuleLine, RuleSentence } from "../DigestRule";
import type { DigestItem } from "../types";

const text = (node: React.ReactElement) => render(node).container.textContent;

describe("a rule in a list", () => {
  it("shows a character that would hide or reorder a form as its code", () => {
    const item = {
      subject: {
        kind: "term",
        term: { replacement: "plan\u202e detpecca", term: "sch\u200beme", forms: ["pl\u3164an"] },
      },
      sentence: "",
    } as Pick<DigestItem, "subject" | "sentence">;
    expect(text(<RuleLine item={item} />)).toBe("plan\\u202e detpecca, not sch\\u200beme");
    expect(text(<RuleSentence item={item} />)).toBe(
      "Write plan\\u202e detpecca, not sch\\u200beme / pl\\u3164an",
    );
  });

  it("names the voice a suggestion changes, and not its record", () => {
    const item = {
      subject: { kind: "note", text: "voice profile maMbvyCG edited" },
      sentence: 'Edit the voice "Docs": tone',
    } as Pick<DigestItem, "subject" | "sentence">;
    expect(text(<RuleLine item={item} />)).toBe('Edit the voice "Docs": tone');
    expect(text(<RuleSentence item={item} />)).toBe('Edit the voice "Docs": tone');
  });

  it("shows the codes in a note, which has no forms", () => {
    const item = {
      subject: { kind: "note", text: "Say\u2800 it" },
      sentence: "",
    } as Pick<DigestItem, "subject" | "sentence">;
    expect(text(<RuleLine item={item} />)).toBe("Say\\u2800 it");
  });
});
