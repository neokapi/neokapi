import type { Appearance, CustomFontSource } from "@stripe/stripe-js";
import { hexOf } from "./formLook";

/** The colors, the radius and the font of the page, for Stripe's fields for a card. */
export interface CardLook {
  appearance: Appearance;
  fonts: CustomFontSource[];
}

export async function cardLook(place: Element): Promise<CardLook> {
  return { appearance: cardAppearance(place), fonts: await fontsOf(fontFamily(place)) };
}

/**
 * The look of our own inputs (Input in ui-primitives) in a dialog, in the present theme at
 * `place`. Each color comes from a variable of the theme: the computed background of the
 * dialog still has the color from before while it changes.
 */
export function cardAppearance(place: Element): Appearance {
  const style = getComputedStyle(place);
  const color = (name: string) => hexOf(style.getPropertyValue(name));
  const ring = color("--ring");
  return {
    theme: place.closest(".dark") ? "night" : "stripe",
    variables: defined({
      fontFamily: fontFamily(place),
      // Safari on a phone zooms into a field with a smaller text.
      fontSizeBase: window.innerWidth < 768 ? "16px" : "14px",
      borderRadius: pixels(style.getPropertyValue("--radius")),
      colorPrimary: color("--primary"),
      colorBackground: color("--background"),
      colorText: color("--foreground"),
      colorTextSecondary: color("--muted-foreground"),
      colorTextPlaceholder: color("--muted-foreground"),
      colorDanger: color("--destructive"),
      inputColorBorder: color("--input"),
      inputBoxShadow: "none",
      inputFocusColorBorder: ring,
      inputFocusBoxShadow: ring && `0 0 0 3px ${ring}80`,
    }),
  };
}

/** Calls `changed` when the theme of the page changes, and returns the function that stops it. */
export function onThemeChange(changed: () => void): () => void {
  const observer = new MutationObserver(changed);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  return () => observer.disconnect();
}

function fontFamily(place: Element): string {
  return getComputedStyle(place).fontFamily;
}

/** A length in rem as pixels, because a frame of Stripe has a root size of its own. */
function pixels(length: string): string | undefined {
  const rem = /^([\d.]+)rem$/.exec(length.trim());
  if (!rem) return length.trim() || undefined;
  const root = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
  return `${parseFloat(rem[1]) * root}px`;
}

function defined<T extends object>(values: T): T {
  return Object.fromEntries(
    Object.entries(values).filter(([, value]) => value !== undefined && value !== ""),
  ) as T;
}

/**
 * The files of the first font in `family`, as data. The browser lets no frame of another
 * site load them from ours. Without them the fields have the next font in the list.
 */
async function fontsOf(family: string): Promise<CustomFontSource[]> {
  const name = unquoted(family.split(",")[0]);
  const faces = Array.from(document.styleSheets)
    .flatMap(rulesOf)
    .filter((rule) => rule instanceof CSSFontFaceRule)
    .filter(({ style }) => unquoted(style.getPropertyValue("font-family")) === name)
    .filter(({ style }) => (style.getPropertyValue("font-style") || "normal") === "normal");
  const fonts = await Promise.all(faces.map((face) => fontOf(name, face).catch(() => undefined)));
  return fonts.filter((font) => font !== undefined);
}

/** The rules of a style sheet, and none for one of another site, which the browser protects. */
function rulesOf(sheet: CSSStyleSheet): CSSRule[] {
  try {
    return Array.from(sheet.cssRules);
  } catch {
    return [];
  }
}

async function fontOf(family: string, face: CSSFontFaceRule): Promise<CustomFontSource> {
  const { style } = face;
  const [, file] = /url\(["']?([^"')]+)["']?\)/.exec(style.getPropertyValue("src")) ?? [];
  if (!file) throw new Error("the font has no file");
  const url = new URL(file, face.parentStyleSheet?.href ?? document.baseURI);
  const response = await fetch(url);
  if (!response.ok) throw new Error(`the font was not read: ${response.status}`);
  return defined<CustomFontSource>({
    family,
    src: `url(${await dataUrl(await response.blob())})`,
    weight: style.getPropertyValue("font-weight"),
    unicodeRange: style.getPropertyValue("unicode-range"),
  });
}

function dataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error ?? new Error("the font was not read"));
    reader.readAsDataURL(blob);
  });
}

function unquoted(name: string): string {
  return name.trim().replace(/^["']|["']$/g, "");
}
