/** The route pattern of a screen, its groups left out: `[ws]/[project]/[locale]`. */
export function routePattern(segments: readonly string[]): string {
  return segments.filter((s) => !(s.startsWith("(") && s.endsWith(")"))).join("/");
}
