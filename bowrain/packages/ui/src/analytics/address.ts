// What a report to a service outside Bowrain may say of an address.

/**
 * The first part of a path whose next part is a secret: the token that claims a
 * project, and the code that admits a member. The server's request log hides
 * the same ones (codePaths in bowrain/observe). A test in @neokapi/bowrain-app
 * reads the route table, and fails when a route has a secret this misses.
 */
const SECRET_FOLLOWS = ["claim", "join"];

const SECRET_IN_PATH = new RegExp(`(/(?:${SECRET_FOLLOWS.join("|")})/)(?!\\$)[^\\s/]+`, "g");

/**
 * The text with each address in it cut to its path, and `*` for a secret in the
 * path. What follows the path can be a search for the words of a document, or a
 * one-time code. The pattern of a route (`/claim/$token`) stays as it is.
 */
export function pathsOnly(text: string): string {
  return text
    .replace(/^((?:https?:\/)?\/[^\s?#]*)[?#].*$/s, "$1")
    .replace(/(\/[^\s?#]*)[?#]\S*/g, "$1")
    .replace(SECRET_IN_PATH, "$1*");
}

/** The page of a document: the page's own name, and then the path of a file. */
const FILE_IN_PATH = /(\/p\/[^\s/]+\/s\/[^\s/]+\/[a-z-]+\/)(?!\$)\S+/g;

/** The text as `pathsOnly` leaves it, with `*` for the path of a document's file. */
export function pagesOnly(text: string): string {
  return pathsOnly(text).replace(FILE_IN_PATH, "$1*");
}

/** An address in a text: where it comes from, and its path. */
const ADDRESS = /(https?:\/\/[^\s/"'<>]+)(\/[^\s"'<>]*)?/g;

/**
 * The text with the page in place of each address. `pagePattern` returns the
 * pattern of a page for its path. An address outside `origin` is cut to where it
 * comes from, because its path can hold the name of a person or of a project.
 */
export function pagePatterns(
  text: string,
  origin: string,
  pagePattern: (path: string) => string,
): string {
  if (text.startsWith("/")) return pagePattern(text);
  return text.replace(ADDRESS, (_, from: string, path = "") =>
    from === origin && path ? from + pagePattern(path) : from,
  );
}

/**
 * A copy of a report with `change` made to every text in it, wherever the
 * library that made the report put the text. `change` gets the name of the
 * property that holds the text, and answers nothing to leave it out. The
 * properties named in `leave` stay as they are, and so does anything but plain
 * data.
 */
export function changeTexts<T>(
  report: T,
  change: (text: string, name: string) => string | undefined,
  leave: readonly string[] = [],
): T {
  const copy = (value: unknown, name: string): unknown => {
    if (leave.includes(name)) return value;
    if (typeof value === "string") return change(value, name);
    if (Array.isArray(value)) return value.map((held) => copy(held, name));
    if (!value || Object.getPrototypeOf(value) !== Object.prototype) return value;
    return Object.fromEntries(Object.entries(value).map(([key, held]) => [key, copy(held, key)]));
  };
  return copy(report, "") as T;
}
