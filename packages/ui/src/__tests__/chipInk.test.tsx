// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { TagChipComponent } from "../components/editor/TagChipComponent";
import { InlineCodeChip } from "../components/preview/inlineContent";
import type { SpanInfo } from "../types/span";
import { getDefaultRegistry } from "../vocabularies";

afterEach(cleanup);

type Rgb = [number, number, number];

const encode = (x: number) =>
  Math.min(1, Math.max(0, x <= 0.0031308 ? 12.92 * x : 1.055 * x ** (1 / 2.4) - 0.055));
const decode = (x: number) => (x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4);

function oklch(l: number, c: number, h: number): Rgb {
  const a = c * Math.cos((h * Math.PI) / 180);
  const b = c * Math.sin((h * Math.PI) / 180);
  const L = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const M = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const S = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    encode(4.0767416621 * L - 3.3077115913 * M + 0.2309699292 * S),
    encode(-1.2684380046 * L + 2.6097574011 * M - 0.3413193965 * S),
    encode(-0.0041960863 * L - 0.7034186147 * M + 1.707614701 * S),
  ];
}

const over = (top: Rgb, alpha: number, ground: Rgb): Rgb =>
  top.map((x, i) => x * alpha + ground[i] * (1 - alpha)) as Rgb;

function contrast(a: Rgb, b: Rgb): number {
  const light = (c: Rgb) => 0.2126 * decode(c[0]) + 0.7152 * decode(c[1]) + 0.0722 * decode(c[2]);
  const [hi, lo] = [light(a), light(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

/** The value of a token in the light and the dark theme of a colour file. */
function token(file: string, name: string): [Rgb, Rgb] {
  const css = readFileSync(join(import.meta.dirname, "../styles", file), "utf8");
  const found = [
    ...css.matchAll(new RegExp(`--${name}: oklch\\(([\\d.]+) ([\\d.]+) ([\\d.]+)\\)`, "g")),
  ];
  expect(found.length, `${name} in ${file}`).toBeGreaterThanOrEqual(1);
  const [light, dark = light] = found.map((m) => oklch(Number(m[1]), Number(m[2]), Number(m[3])));
  return [light, dark];
}

const registry = getDefaultRegistry();
const types = registry.categories().flatMap((c) => registry.typesInCategory(c));

/** The least any part of a chip fades its ink: its number and its mark. */
const FADED = 0.7;

describe("the words of a code chip", () => {
  it.each(["kapi-colors.css", "theme-colors.css"])("read on every fill, in %s", (file) => {
    const ink = token(file, "foreground");
    const pale: string[] = [];
    for (const type of new Set([...types, "custom:unknown"])) {
      const bg = registry.lookupOrFallback(type).color.bg;
      const [r, g, b, alpha = 1] = bg.match(/[\d.]+/g)!.map(Number);
      const fill: Rgb = [r / 255, g / 255, b / 255];
      for (const name of ["background", "card", "muted", "popover"]) {
        token(file, name).forEach((ground, theme) => {
          const chip = over(fill, alpha, ground);
          const ratio = contrast(over(ink[theme], FADED, chip), chip);
          if (ratio < 4.5) pale.push(`${type} on ${name}, ${theme ? "dark" : "light"}: ${ratio}`);
        });
      }
    }
    expect(pale).toEqual([]);
  });

  it("take the ink of the page, and leave the colour to the fill and the border", () => {
    const span: SpanInfo = {
      span_type: "placeholder",
      type: "code:variable",
      id: "1",
      data: "{n}",
    };
    const { container } = render(
      <>
        <TagChipComponent spanInfo={span} />
        <InlineCodeChip code={{ offset: 0, span }} />
      </>,
    );
    const chips = [
      ...container.querySelectorAll<HTMLElement>("[data-tag-chip], [data-inline-code]"),
    ];
    expect(chips).toHaveLength(2);
    for (const { style } of chips) {
      expect(style.color).toBe("var(--doc-fg, var(--foreground))");
      expect(style.backgroundColor).toBe("rgba(234, 88, 12, 0.15)");
    }
  });
});
