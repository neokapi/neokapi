import type { FormLook } from "@neokapi/bowrain-client";
import { uiLocaleTag } from "@neokapi/ui-primitives";

/** The language of the page and the color behind `place`, for Stripe's form. */
export function formLook(place: Element | null): FormLook {
  return { background: place ? colorBehind(place) : undefined, language: uiLocaleTag() };
}

/** The color of the nearest element with a background, as "#rrggbb". */
function colorBehind(place: Element): string | undefined {
  for (let el: Element | null = place; el; el = el.parentElement) {
    const color = hexOf(getComputedStyle(el).backgroundColor);
    if (color) return color;
  }
  return undefined;
}

/**
 * A color of the page as "#rrggbb", and undefined for a transparent one. The browser
 * converts it, because the theme has colors in OKLCH and Stripe takes only this form.
 */
export function hexOf(color: string): string | undefined {
  const context = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  if (!color || !context) return undefined;
  context.fillStyle = color;
  context.fillRect(0, 0, 1, 1);
  const [red, green, blue, alpha] = context.getImageData(0, 0, 1, 1).data;
  if (alpha !== 255) return undefined;
  return `#${[red, green, blue].map((part) => part.toString(16).padStart(2, "0")).join("")}`;
}
