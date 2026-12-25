import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { formatICU, resolveICU } from "../src/runtime/icu.ts";

// The CLI and the hosted review panel have no catalog. formatICU gives them a
// plural form chosen by the language's rules, as finished text.
describe("formatICU", () => {
  const holes =
    "{count, plural, one {# target left out of {locale}: it does not carry its source's placeholders} other {# targets left out of {locale}: they do not carry their source's placeholders}}";

  it("picks the form by count and fills nested arguments", () => {
    expect(formatICU(holes, { count: 1, locale: "nb" })).toBe(
      "1 target left out of nb: it does not carry its source's placeholders",
    );
    expect(formatICU(holes, { count: 0, locale: "nb" })).toBe(
      "0 targets left out of nb: they do not carry their source's placeholders",
    );
  });

  it("gives back the braces a value holds", () => {
    expect(
      formatICU("{count, plural, one {# file} other {# files}} → {out}", {
        count: 3,
        out: "dist/{x}",
      }),
    ).toBe("3 files → dist/{x}");
  });
});

describe("ICU resolver", () => {
  describe("plural", () => {
    it('resolves "one" form', () => {
      const text = "{count, plural, one {# message} other {# messages}}";
      expect(resolveICU(text, { count: 1 }, "en")).toBe("1 message");
    });

    it('resolves "other" form', () => {
      const text = "{count, plural, one {# message} other {# messages}}";
      expect(resolveICU(text, { count: 5 }, "en")).toBe("5 messages");
    });

    it("resolves zero form", () => {
      const text = "{count, plural, =0 {No messages} one {# message} other {# messages}}";
      expect(resolveICU(text, { count: 0 }, "en")).toBe("No messages");
    });

    it("handles tokens within branches", () => {
      const text =
        "{count, plural, one {{count} unread message from {name}} other {{count} unread messages from {name}}}";
      expect(resolveICU(text, { count: 3, name: "Alice" }, "en")).toBe(
        "3 unread messages from Alice",
      );
    });
  });

  describe("select", () => {
    it("resolves matching value", () => {
      const text = "{gender, select, male {his} female {her} other {their}}";
      expect(resolveICU(text, { gender: "male" }, "en")).toBe("his");
      expect(resolveICU(text, { gender: "female" }, "en")).toBe("her");
    });

    it("falls back to other", () => {
      const text = "{gender, select, male {his} female {her} other {their}}";
      expect(resolveICU(text, { gender: "nonbinary" }, "en")).toBe("their");
    });

    it("handles tokens within branches", () => {
      const text =
        "{gender, select, male {{name} updated his profile} female {{name} updated her profile} other {{name} updated their profile}}";
      expect(resolveICU(text, { gender: "female", name: "Alice" }, "en")).toBe(
        "Alice updated her profile",
      );
    });
  });

  describe("a plural inside another", () => {
    const text =
      "{count, plural, one {# text in {languages, plural, one {# language} other {# languages}}} other {# texts{who, select, me {, # of mine} other {}} in {languages, plural, one {# language} other {# languages}}, # in all}}";

    it("gives each # to the plural it stands in", () => {
      expect(resolveICU(text, { count: 4, languages: 3, who: "" }, "en")).toBe(
        "4 texts in 3 languages, 4 in all",
      );
      expect(resolveICU(text, { count: 1, languages: 1, who: "" }, "en")).toBe(
        "1 text in 1 language",
      );
    });

    it("gives the # of a select to the plural around it", () => {
      expect(resolveICU(text, { count: 1200, languages: 2, who: "me" }, "en")).toBe(
        "1,200 texts, 1,200 of mine in 2 languages, 1,200 in all",
      );
    });
  });

  describe("simple substitution", () => {
    it("substitutes tokens", () => {
      const text = "Hello, {name}!";
      expect(resolveICU(text, { name: "World" }, "en")).toBe("Hello, World!");
    });
  });

  describe("no params", () => {
    it("returns text as-is when no params", () => {
      expect(resolveICU("Hello", undefined, "en")).toBe("Hello");
    });
  });

  // Hermes, React Native's engine, carries Intl without PluralRules.
  describe("without Intl.PluralRules", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("picks the English rule rather than throwing", () => {
      vi.stubGlobal("Intl", { ...Intl, PluralRules: undefined });
      const text = "{count, plural, one {{name}: 1 block} other {{name}: {count} blocks}}";
      expect(resolveICU(text, { count: 1, name: "a" }, "nb")).toBe("a: 1 block");
      expect(resolveICU(text, { count: 0, name: "a" }, "nb")).toBe("a: 0 blocks");
      expect(resolveICU(text, { count: 3, name: "a" }, "nb")).toBe("a: 3 blocks");
      const ordinal = "{n, selectordinal, one {#st} other {#th}}";
      expect(resolveICU(ordinal, { n: 4 }, "en")).toBe("4th");
    });
  });
});
