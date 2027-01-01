import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, it, expect } from "vite-plus/test";
import { parsePassageLink } from "@neokapi/kapi-format";
import { pagesOnly, pathsOnly } from "@neokapi/ui/analytics/address.ts";
import { pagePattern } from "../page-pattern";
import { AuthLayout } from "./auth-layout";
import { createBowrainRouter } from "./index";
import { pageTargets } from "./places";

// TanStack Router's internal types are complex; use loose typing for structural tests.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type AnyRoute = any;

const newRouter = () => createBowrainRouter({ queryClient: undefined!, api: undefined! });

/** The route an address opens, with the search the route read from it. */
function opens(address: string): AnyRoute {
  const router = newRouter();
  const url = new URL(address, "https://bowrain.example");
  const matches = router.matchRoutes(url.pathname, router.options.parseSearch!(url.search));
  return matches[matches.length - 1];
}

// Analytics and error reports hold the path of a page. A secret in it opens
// something for whoever has it.
it("keeps every secret in a page's path out of reports", () => {
  const paths = Object.keys(newRouter().routesByPath);
  const withSecret = paths.filter((path) => /\$\w*(token|code|secret|password)/i.test(path));
  expect(withSecret).toEqual(expect.arrayContaining(["/claim/$token", "/join/$code"]));
  for (const path of withSecret) {
    const page = path.replace(/\$\w*/g, "the-secret");
    expect(pathsOnly(page), `${path} is missing from SECRET_FOLLOWS`).not.toContain("the-secret");
  }
});

it("keeps the file of every document's page out of analytics", () => {
  const documents = Object.keys(newRouter().routesByPath).filter((path) => path.endsWith("/$"));
  expect(documents).toContain("/$workspace/p/$projectId/s/$stream/at/$");
  for (const path of documents) {
    const page = path.replace(/\$$/, "docs/merger.md").replace(/\$\w+/g, "x");
    expect(pagesOnly(page), `FILE_IN_PATH misses ${path}`).not.toContain("merger");
  }
});

// The parts of a page's path that a route takes from its content are left out,
// and every other one is there.
it("tells analytics the pattern of every page", () => {
  const paths = Object.keys(newRouter().routesByPath);
  expect(paths).toEqual(expect.arrayContaining(["/$workspace/review", "/join/$code", "/pricing"]));
  for (const path of paths) {
    const page = path.replace(/\$$/, "docs/merger.md").replace(/\$\w+/g, "lovelace");
    const pattern = path.replace(/\$(?!workspace)\w*/g, "*");
    expect(pagePattern(pagesOnly(page)), `a word of ${path} is missing`).toBe(pattern);
  }
});

describe("the places' pages", () => {
  it.each(Object.values(pageTargets).flatMap((tabs) => Object.values(tabs)))(
    "has a route at %s",
    (target) => {
      const router = newRouter();
      const { href } = router.buildLocation({ to: target, params: { workspace: "acme" } });
      expect(opens(href).fullPath.replace(/\/$/, "")).toBe(target);
    },
  );

  // The picker's choice travels in the search of every place.
  it.each(["/acme", "/acme/review", "/acme/content", "/acme/context/terms", "/acme/settings"])(
    "reads the picked project and stream on %s",
    (address) => {
      expect(opens(`${address}?project=proj-1&stream=v2`).search).toMatchObject({
        project: "proj-1",
        stream: "v2",
      });
      expect(opens(address).search.project).toBeUndefined();
    },
  );

  it("keeps what the documents are narrowed to beside the picked project", () => {
    const search = {
      project: "proj-1",
      collection: "docs",
      locale: "nb",
      show: "waiting",
    } as const;
    const { href } = newRouter().buildLocation({
      to: "/$workspace/content",
      params: { workspace: "acme" },
      search,
    });
    expect(opens(href).search).toMatchObject(search);
  });

  it("opens Review on an item, and on a part of the queue", () => {
    expect(opens("/acme/review?item=question:s-1&assigned=me").search).toMatchObject({
      item: "question:s-1",
      assigned: "me",
    });
    expect(opens("/acme/review?project=p&kind=translation&locale=fr&collection=").search).toEqual(
      expect.objectContaining({ kind: "translation", locale: "fr", collection: "" }),
    );
  });

  // Terms is a list beside a detail pane, and the selected term is the child
  // segment. Both addresses match the list route first, so moving the selection
  // keeps the page mounted with its search and scroll position.
  it("keeps the Terms list mounted when a term is selected", () => {
    const router = newRouter();
    const list = "/$workspace/places/context/terms";
    const one = router.matchRoutes("/acme/context/terms/c-checkout", undefined);
    const ids = one.map((m) => (m as AnyRoute).routeId as string);
    expect(ids).toContain(list);
    expect(ids[ids.length - 1]).toBe(`${list}/$cid`);
    expect((one[one.length - 1] as AnyRoute).params.cid).toBe("c-checkout");
  });
});

// An invitation, a claim and the first steps name people and projects. The shell
// marks every page of a workspace as content, and this layout marks the others.
it("marks a page outside a workspace as content, for a session recording", () => {
  const outside = Object.keys(newRouter().routesById).filter(
    (id) => id !== "__root__" && !id.startsWith("/$workspace") && !id.startsWith("/auth"),
  );
  // The first sends people on, or says that they have no workspace. The second sends them on.
  expect(outside).toEqual(["/", "/settings"]);
  expect(AuthLayout().props).toHaveProperty("data-sensitive");
});

/**
 * Addresses that software outside the web app opens: emails already sent,
 * stored notifications, pull request comments, installed phone apps and
 * kapi-bowrain plugins. Each row names who sends the address and where a person
 * arrives.
 */
describe("addresses linked from outside", () => {
  const redirects: [sender: string, from: string, to: string][] = [
    [
      "kapi-bowrain and the review-request email: a change",
      "/acme/context/changes/ch-1",
      "/acme/review?item=change%3Ach-1",
    ],
    [
      "a notification and the review-request email of an earlier server: a change",
      "/acme/review/changes/ch-1",
      "/acme/review?item=change%3Ach-1",
    ],
    [
      "kapi push and the pull request preview report: a project's stream",
      "/acme/p/proj-1/s/feat%2Fx",
      "/acme/content?project=proj-1&stream=feat%2Fx",
    ],
    [
      "the pull request impact comment: a project",
      "/acme/p/proj-1",
      "/acme/content?project=proj-1",
    ],
    [
      "a notification and the job-failed email: a project's runs",
      "/acme/p/proj-1/s/main/runs",
      "/acme?project=proj-1",
    ],
    [
      "a notification and the job-failed email of an earlier server: a project's runs",
      "/acme/runs?project=proj-1",
      "/acme?project=proj-1",
    ],
    [
      "task emails, notifications and an earlier kapi push",
      "/acme/tasks?project=proj-1",
      "/acme/review?project=proj-1",
    ],
    [
      "a copied link to what changed in a period",
      "/acme/activity/context?project=proj-1&since=2026-12-01T00%3A00%3A00Z",
      "/acme?project=proj-1&since=2026-12-01T00%3A00%3A00Z",
    ],
    ["a copied link to the activity of a workspace", "/acme/activity", "/acme"],
    [
      "a notification: a project's review",
      "/acme/p/proj-1/s/main/review",
      "/acme/review?project=proj-1",
    ],
    [
      "a notification and the phone app: a project's source proposals",
      "/acme/p/proj-1/s/main/review?proposals=true",
      "/acme/review?project=proj-1&kind=source",
    ],
    [
      "a notification of an earlier server: a project's source proposals",
      "/acme/review?project=proj-1&proposals=true",
      "/acme/review?project=proj-1&kind=source",
    ],
    [
      "a notification about a language's progress",
      "/acme/p/proj-1/s/spring/languages",
      "/acme?project=proj-1&stream=spring",
    ],
    [
      "a notification of an earlier server: a project's languages",
      "/acme/content/languages?project=proj-1&stream=spring",
      "/acme?project=proj-1&stream=spring",
    ],
    [
      "a notification of an earlier server: a language of a project",
      "/acme/content/languages?project=proj-1&locale=zh-Hant",
      "/acme/content?project=proj-1&locale=zh-Hant",
    ],
    [
      "a notification about the voice scores",
      "/acme/context/dashboard",
      "/acme/context/voice/compliance",
    ],
    [
      "a copied link to a pinned collection",
      "/acme/p/proj-1/s/main/pinned?collection=c-1",
      "/acme/context/explorer/pinned?collection=c-1&project=proj-1",
    ],
  ];

  /** Where the redirects from an address lead. */
  function follow(from: string): { to: string; href: string } {
    const router = newRouter();
    const hop = (address: string) => {
      const leaf = opens(address);
      const route = router.routesById[leaf.routeId as keyof typeof router.routesById] as AnyRoute;
      const { searchParams } = new URL(address, "https://bowrain.example");
      try {
        route.options.beforeLoad?.({
          params: leaf.params,
          search: leaf.search,
          location: { search: Object.fromEntries(searchParams) },
        });
      } catch (err) {
        return (err as AnyRoute).options as AnyRoute;
      }
      return undefined;
    };
    let last: AnyRoute;
    for (let at: string | undefined = from; at;) {
      const thrown: AnyRoute = hop(at);
      // Back from the page returns to where the link was, not to the redirect.
      if (thrown) expect(thrown.replace).toBe(true);
      last = thrown ?? last;
      at = thrown && router.buildLocation(thrown).href;
    }
    expect(last, "the address must redirect").toBeDefined();
    return { to: last.to as string, href: router.buildLocation(last).href };
  }

  it.each(redirects)("%s", (_sender, from, to) => {
    const { to: route, href } = follow(from);
    expect(href).toBe(to);
    // The first page of a place is matched with a slash at its end.
    expect(opens(to).fullPath.replace(/\/$/, "")).toBe(route);
  });

  it.each(redirects)("%s, with the rest of its query", (_sender, from, to) => {
    const { href } = follow(`${from}${from.includes("?") ? "&" : "?"}theme=dark`);
    const want = new URL(to, "https://app.example.test");
    want.searchParams.set("theme", "dark");
    const got = new URL(href, "https://app.example.test");
    expect(got.pathname).toBe(want.pathname);
    expect(Object.fromEntries(got.searchParams)).toEqual(Object.fromEntries(want.searchParams));
  });

  const kept: [sender: string, address: string, route: string][] = [
    [
      "a notification about a translation task",
      "/acme/content?project=proj-1&locale=nb&show=untranslated",
      "/$workspace/content",
    ],
    [
      "a notification that drafting stopped",
      "/acme/runs/run-1?project=proj-1&stream=spring",
      "/$workspace/runs/$run",
    ],
    ["the welcome email", "/acme", "/$workspace/"],
    [
      "a graph node shared from the phone",
      "/acme/context/explorer?project=proj-1&view=focus&node=block:b-1",
      "/$workspace/context/explorer",
    ],
    ["the payment provider's return", "/acme/settings/billing", "/$workspace/settings/billing"],
    [
      "the payment page",
      "/acme/settings/billing/pay?plan=team",
      "/$workspace/settings/billing/pay",
    ],
    ["the phone app's account screen", "/settings", "/settings"],
    ["the invite email", "/join/abc", "/join/$code"],
    ["kapi init", "/claim/tok", "/claim/$token"],
    ["the address confirmation email", "/account/confirm-email", "/account/confirm-email"],
    ["the phone app's account deletion", "/account/delete", "/account/delete"],
    ["the server, after an account is deleted", "/account/deleted", "/account/deleted"],
    ["the server, without a session", "/account/session-ended", "/account/session-ended"],
    ["GitHub, after an install", "/github/setup", "/github/setup"],
    ["kapi auth login", "/device/verify", "/device/verify"],
  ];

  it.each(kept)("%s keeps its address", (_sender, address, route) => {
    expect(opens(address).fullPath).toBe(route);
  });

  it("a notification about a note on a block opens the editor on that block", () => {
    const leaf = opens("/acme/p/proj-1/s/pr%2F12/translate/a%20b/c.json?block=u-1%2F2");
    expect(leaf.fullPath).toBe("/$workspace/p/$projectId/s/$stream/translate/$");
    expect(leaf.params).toMatchObject({ stream: "pr/12", _splat: "a b/c.json" });
    expect(leaf.search.block).toBe("u-1/2");
  });
});

describe("a document's address", () => {
  // The per-file editor surfaces address an item by its NAME — the coordinate
  // the server resolves — and names carry slashes. The name is therefore the
  // route's trailing SPLAT, carried as real path segments: a percent-encoded
  // `%2F` inside a single `$itemName` segment matched in dev but not behind the
  // production CDN, so nothing may depend on `%2F` surviving the round trip.
  it("round-trips a nested item name through the editor route", () => {
    const router = createBowrainRouter({ queryClient: undefined!, api: undefined! });
    const itemName = "apps/kapi-desktop/frontend/category.kbf.json";

    const href = router.buildLocation({
      to: "/$workspace/p/$projectId/s/$stream/translate/$",
      params: { workspace: "acme", projectId: "proj-1", stream: "main", _splat: itemName },
    }).href;

    // Real slashes, no percent-encoding: the name spans as many segments as it
    // has parts, and the surface segment leads so the splat can trail.
    expect(href).toBe(
      "/acme/p/proj-1/s/main/translate/apps/kapi-desktop/frontend/category.kbf.json",
    );
    expect(href).not.toContain("%2F");

    const matches = router.matchRoutes(href, undefined);
    const leaf = matches[matches.length - 1] as AnyRoute;
    expect(leaf.routeId).toBe("/$workspace/p/$projectId/s/$stream/translate/$");
    expect(leaf.params._splat).toBe(itemName);
  });

  it("matches a flat item name on each editor surface", () => {
    const router = createBowrainRouter({ queryClient: undefined!, api: undefined! });
    for (const surface of ["translate", "pre-process"]) {
      const matches = router.matchRoutes(
        `/acme/p/proj-1/s/main/${surface}/about-us.html`,
        undefined,
      );
      const leaf = matches[matches.length - 1] as AnyRoute;
      expect(leaf.routeId).toBe(`/$workspace/p/$projectId/s/$stream/${surface}/$`);
      expect(leaf.params._splat).toBe("about-us.html");
    }
  });

  // A name whose segments need escaping (a space, a hash) still round-trips:
  // each segment is encoded on its own, and the slashes between them are not.
  it("encodes within segments but never the separators", () => {
    const router = createBowrainRouter({ queryClient: undefined!, api: undefined! });
    const itemName = "docs/release notes/v1#2.md";

    const href = router.buildLocation({
      to: "/$workspace/p/$projectId/s/$stream/translate/$",
      params: { workspace: "acme", projectId: "proj-1", stream: "main", _splat: itemName },
    }).href;

    expect(href).not.toContain("%2F");
    const matches = router.matchRoutes(href, undefined);
    expect((matches[matches.length - 1] as AnyRoute).params._splat).toBe(itemName);
  });

  it("leads an old address of a document's findings to the document", () => {
    const router = newRouter();
    const old = opens("/acme/p/proj-1/s/pr%2F12/read/docs/a%20b.md?block=404");
    let to: AnyRoute;
    try {
      (router.routesById as AnyRoute)[old.routeId].options.beforeLoad(old);
    } catch (thrown) {
      to = thrown;
    }
    expect(to.options.replace).toBe(true);
    expect(router.buildLocation(to.options).href).toBe(
      "/acme/p/proj-1/s/pr%2F12/at/docs/a%20b.md?block=%22404%22",
    );
  });
});

/**
 * The link to a place in a document. Go writes it, and the cases are the ones
 * Go is tested with. The words after the `#` are gone before the router reads
 * the address (passage-link.test.tsx).
 */
describe("a passage link", () => {
  interface Case {
    name: string;
    workspace: string;
    project: string;
    stream: string;
    at: { doc: string; block?: string; edition?: string };
    link: string;
  }
  const cases: Case[] = JSON.parse(
    readFileSync(
      join(import.meta.dirname, "../../../../../core/passage/testdata/links.json"),
      "utf8",
    ),
  );

  it.each(cases)("$name opens its page", ({ workspace, project, stream, at, link }) => {
    const { hash, pathname, search } = new URL(link);
    const leaf = opens(link.slice(0, link.length - hash.length));
    expect(leaf.fullPath).toBe("/$workspace/p/$projectId/s/$stream/at/$");
    expect(leaf.params).toMatchObject({ workspace, projectId: project, stream, _splat: at.doc });
    expect(leaf.search.block === undefined ? undefined : String(leaf.search.block)).toBe(at.block);
    expect(leaf.search.edition).toBe(at.edition);

    // The router writes the address again from what it read. It names the same
    // place, and a block called 404 or 1.10 keeps its name.
    const again = newRouter().buildLocation({
      to: leaf.fullPath,
      params: leaf.params,
      search: leaf.search,
    });
    const read = parsePassageLink(again.publicHref);
    const {
      words: _words,
      occurrence: _occurrence,
      ...place
    } = parsePassageLink(pathname + search)!;
    expect(read).toEqual(place);
  });

  it.each(["404", "1.10", "1e5", "007", "true", "null", "12345678901234567890"])(
    "keeps a block called %s",
    (block) => {
      const leaf = opens(`/acme/p/proj-1/s/main/at/a.json?block=${block}`);
      expect(String(leaf.search.block)).toBe(block);
    },
  );
});
