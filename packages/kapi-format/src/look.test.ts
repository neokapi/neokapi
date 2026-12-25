import { describe, expect, it } from "vite-plus/test";
import { drawLook, LOOK_SCALE, type DocumentLook, type ThemedColor } from "./look.ts";

const THEMES = ["light", "dark"] as const;

/** WCAG 2 contrast, written on its own so that the rule is not its own judge. */
function contrast(a: string, b: string): number {
  const luminance = (hex: string) => {
    const [r, g, b] = [1, 3, 5].map((i) => {
      const v = Number.parseInt(hex.slice(i, i + 2), 16) / 255;
      return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
}

const look = (color?: string, background?: string): DocumentLook => ({
  ...(color ? { color: { value: color } } : {}),
  ...(background ? { background: { value: background } } : {}),
});

/** The pages, cards, heading rows and tints a text without a background stands on. */
const PAGES = {
  light: ["#ffffff", "#f8fafc", "#f4f4f3", "#ecf1f5", "#eff5f5"],
  dark: ["#11161d", "#181d24", "#1c1e22", "#23282f", "#2b2f36", "#2f363b"],
};

describe("drawLook", () => {
  // Every colour in steps of 51, on every other and on the page.
  const steps = ["00", "33", "66", "99", "cc", "ff"];
  const colors = steps.flatMap((r) => steps.flatMap((g) => steps.map((b) => `#${r}${g}${b}`)));

  it("keeps every colour readable on every background, in both themes", () => {
    let least = 21;
    for (const background of colors.filter((c) => c !== "#ffffff")) {
      for (const color of [undefined, ...colors]) {
        const drawn = drawLook(look(color, background));
        for (const theme of THEMES) {
          least = Math.min(least, contrast(drawn.color![theme], drawn.background![theme]));
        }
      }
    }
    expect(least).toBeGreaterThanOrEqual(4.5);
  });

  it("keeps every colour readable on the page, in both themes", () => {
    for (const color of colors) {
      const drawn = drawLook(look(color)).color;
      if (!drawn) continue;
      for (const theme of THEMES) {
        for (const page of PAGES[theme]) {
          expect(contrast(drawn[theme], page), `${color} on ${page}`).toBeGreaterThanOrEqual(4.5);
        }
      }
    }
  });

  it("keeps a colour readable on the cell it stands in", () => {
    const cell = drawLook(look(undefined, "#1f3864")).background!;
    for (const color of colors) {
      const drawn = drawLook(look(color), cell).color!;
      for (const theme of THEMES) {
        expect(contrast(drawn[theme], cell[theme])).toBeGreaterThanOrEqual(4.5);
      }
    }
  });

  it("draws a colour that can be read as the document has it", () => {
    expect(drawLook(look("#c00000")).color?.light).toBe("#c00000");
    expect(drawLook(look("#ffffff", "#1f3864"))).toEqual({
      color: { light: "#ffffff", dark: "#ffffff" },
      background: { light: "#1f3864", dark: "#1f3864" },
    });
  });

  it("never lets a text vanish into the page", () => {
    // White text whose dark cell could not be read, and a yellow one.
    for (const color of ["#ffffff", "#ffff00", "#d9d9d9"]) {
      const drawn = drawLook(look(color)).color!;
      expect(contrast(drawn.light, "#ffffff")).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("leaves the ordinary ink to the page", () => {
    expect(drawLook(look("#000000"))).toEqual({});
    expect(drawLook(look("#222222"))).toEqual({});
    expect(drawLook(look("#000000", "#ffffff"))).toEqual({});
  });

  it("finds an ink for a background that comes with none", () => {
    const dark = (c: ThemedColor, theme: "light" | "dark") => contrast(c[theme], "#ffffff") > 4.5;
    const onYellow = drawLook(look(undefined, "#ffff00"));
    const onNavy = drawLook(look(undefined, "#1f3864"));
    expect(dark(onYellow.color!, "light")).toBe(true);
    expect(dark(onNavy.color!, "light")).toBe(false);
  });

  it("draws a pale background dark in a dark theme, and keeps a strong one", () => {
    const pale = drawLook(look(undefined, "#dae3f3")).background!;
    expect(pale.light).toBe("#dae3f3");
    expect(contrast(pale.dark, "#ffffff")).toBeGreaterThan(7);
    expect(drawLook(look(undefined, "#ffff00")).background).toEqual({
      light: "#ffff00",
      dark: "#ffff00",
    });
  });

  it("takes nothing but a colour for a colour", () => {
    const crafted = [
      "red",
      "red;background:url(https://example.com/x)",
      "#fff",
      "#ff0000;x:y",
      "#ff00zz",
      "var(--card)",
      "#".padEnd(1e6, "f"),
      "",
      " #ff0000",
    ];
    for (const value of crafted) {
      expect(drawLook(look(value, value))).toEqual({});
    }
    const odd = { color: { value: 5 }, background: {}, align: "left;x", size: "200px" };
    expect(drawLook(odd as unknown as DocumentLook)).toEqual({});
    expect(drawLook(look("#FF0000")).color?.light).toMatch(/^#[0-9a-f]{6}$/);
  });

  it("names a size and an edge it knows, and no other", () => {
    expect(drawLook({ align: "center", size: "x-large" })).toEqual({
      align: "center",
      size: "x-large",
    });
    expect(drawLook({ size: "constructor", align: "toString" })).toEqual({});
    expect(Object.values(LOOK_SCALE)).toEqual([...Object.values(LOOK_SCALE)].sort((a, b) => a - b));
  });
});
