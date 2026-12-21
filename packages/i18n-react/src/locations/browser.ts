/**
 * The part of the render-location collector that runs in the page. It is one
 * self-contained function, so a test driver can send it to the browser as it
 * is (Playwright's `page.evaluate`): it refers to nothing outside its body.
 */

/** One block seen at one place in the running product. */
export interface RenderLocationSighting {
  /** The block hash the build stamped on the element (`data-kapi-id`). */
  hash: string;
  /** Where it was seen: the route, then the nearest landmark, `/`-separated. */
  location: string;
}

/**
 * Lists every block a review build (`review: true`) stamped on a visible
 * element of the current page, with the place it was seen.
 *
 * The place is the route, then the element's nearest landmark: its ARIA role
 * and accessible name, as `dialog:Invite member`. The route is the page's
 * `data-kapi-route` attribute on `<html>` when the app sets one, which names
 * the route pattern (`projects/$projectId/settings`), and the URL path when
 * it does not. Text the page holds but does not show (a closed tab, a hidden
 * menu) is not seen and is left out.
 */
export function locateRenderedBlocks(): RenderLocationSighting[] {
  const LANDMARK_ROLES = new Set([
    "alertdialog",
    "banner",
    "complementary",
    "contentinfo",
    "dialog",
    "form",
    "main",
    "menu",
    "navigation",
    "region",
    "search",
    "tablist",
    "toolbar",
  ]);
  const clean = (s: string, max: number): string =>
    s.replace(/\s+/g, " ").replace(/\//g, "-").trim().slice(0, max).trim();
  const nameOf = (el: Element): string => {
    const label = el.getAttribute("aria-label");
    if (label) return clean(label, 60);
    const ids = el.getAttribute("aria-labelledby");
    if (!ids) return "";
    const text = ids
      .split(/\s+/)
      .map((id) => document.getElementById(id)?.textContent ?? "")
      .join(" ");
    return clean(text, 60);
  };
  const roleOf = (el: Element): string => {
    const explicit = el.getAttribute("role");
    if (explicit) return LANDMARK_ROLES.has(explicit) ? explicit : "";
    switch (el.tagName.toLowerCase()) {
      case "main":
        return "main";
      case "nav":
        return "navigation";
      case "aside":
        return "complementary";
      case "dialog":
        return "dialog";
      case "header":
        return el.parentElement?.closest("article,aside,main,nav,section") ? "" : "banner";
      case "footer":
        return el.parentElement?.closest("article,aside,main,nav,section") ? "" : "contentinfo";
      case "form":
        return nameOf(el) ? "form" : "";
      case "section":
        return nameOf(el) ? "region" : "";
    }
    return "";
  };
  const landmarkOf = (el: Element): string => {
    for (let at: Element | null = el; at; at = at.parentElement) {
      const role = roleOf(at);
      if (!role) continue;
      const name = nameOf(at);
      return name ? `${role}:${name}` : role;
    }
    return "";
  };
  const visible = (el: Element): boolean => {
    const check = (el as Element & { checkVisibility?: (o?: object) => boolean }).checkVisibility;
    if (check) return check.call(el, { visibilityProperty: true, opacityProperty: true });
    return el.getClientRects().length > 0;
  };

  const declared = document.documentElement.getAttribute("data-kapi-route");
  const route = (declared ?? location.pathname)
    .split("/")
    .map((seg) => clean(decodeURIComponent(seg), 80))
    .filter(Boolean)
    .join("/");

  const out: RenderLocationSighting[] = [];
  const seen = new Set<string>();
  const add = (hash: string, el: Element) => {
    const location = [route, landmarkOf(el)].filter(Boolean).join("/") || "page";
    const key = `${hash}\u0000${location}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push({ hash, location });
  };
  for (const el of document.querySelectorAll("[data-kapi-id],[data-kapi-attr]")) {
    if (!visible(el)) continue;
    const id = el.getAttribute("data-kapi-id");
    if (id) add(id, el);
    for (const pair of (el.getAttribute("data-kapi-attr") ?? "").split(/\s+/)) {
      const hash = pair.slice(pair.lastIndexOf(":") + 1);
      if (hash) add(hash, el);
    }
  }
  return out;
}
