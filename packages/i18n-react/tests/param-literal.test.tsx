// @vitest-environment jsdom
/**
 * A parameter's value is text, never message syntax. A change-set name, a
 * stream or a file name comes from somewhere else, and a value spelled like a
 * token ("{actor}", "{0}", a plural) must render as those characters on every
 * path: `t()` and `__t` for strings, `tx()` and `__tx` where a node parameter
 * or an element marker is waiting for its token.
 */
import { act, createElement, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vite-plus/test";

import { __t, __tx, setTranslations, t, tx } from "../src/runtime/index.ts";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function html(node: ReactNode): string {
  const container = document.createElement("div");
  const root = createRoot(container);
  act(() => {
    root.render(node);
  });
  const out = container.innerHTML;
  act(() => root.unmount());
  return out;
}

const VALUES = ["{actor}", "{0}", "{count, plural, other {x}}", "{=m0}", "{/=m0}"];
const bold = createElement("b", null, "Ana");

afterEach(() => setTranslations("en", {}));

describe("a parameter's value renders as its own characters", () => {
  for (const value of VALUES) {
    it(`t() with ${value}`, () => {
      expect(t("{actor} merged {name}", { actor: "Ana", name: value })).toBe(`Ana merged ${value}`);
      // A later parameter is not read out of an earlier one's value.
      expect(t("{name} by {actor}", { name: value, actor: "Ana", 0: "zero" })).toBe(
        `${value} by Ana`,
      );
    });

    it(`t() with ${value} inside a plural`, () => {
      expect(
        t("{count, plural, one {{actor} merged {name}} other {{actor} merged # of {name}}}", {
          count: 2,
          actor: "Ana",
          name: value,
        }),
      ).toBe(`Ana merged 2 of ${value}`);
    });

    it(`__t with ${value} from a translation`, () => {
      setTranslations("nb", { h1: "{name} ble slått sammen av {actor}" });
      expect(__t("h1", "{actor} merged {name}", { actor: "Ana", name: value })).toBe(
        `${value} ble slått sammen av Ana`,
      );
    });

    it(`tx() with ${value} beside a node parameter`, () => {
      const out = html(tx("{actor} merged {name}", { actor: bold, name: value }));
      // The node is drawn once, where the message puts it; the value is text.
      expect(out).toBe(`<b>Ana</b> merged ${escapeHtml(value)}`);
    });

    it(`tx() with ${value} inside a plural beside a node parameter`, () => {
      const out = html(
        tx("{count, plural, one {{actor} pushed to {name}} other {{actor} pushed # to {name}}}", {
          count: 3,
          actor: bold,
          name: value,
        }),
      );
      expect(out).toBe(`<b>Ana</b> pushed 3 to ${escapeHtml(value)}`);
    });

    it(`__tx with ${value} beside an element marker`, () => {
      const link = createElement("a", { href: "/x" });
      const out = html(__tx("h2", "{=m0}Open{/=m0} {name}", { "=m0": link }, { name: value }));
      expect(out).toBe(`<a href="/x">Open</a> ${escapeHtml(value)}`);
    });
  }

  it("keeps a token with no bound value as it is", () => {
    expect(t("{actor} merged {name}", { actor: "Ana" })).toBe("Ana merged {name}");
  });
});

function escapeHtml(s: string): string {
  return s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}
