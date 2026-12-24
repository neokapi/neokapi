/**
 * @neokapi/kapi-format: the one link that opens a place in a document, on the
 * web, on a phone and on a desktop.
 *
 *     <server>/<workspace>/p/<project>/s/<stream>/at/<document>?block=…&edition=…#words=…&occurrence=…
 *
 * Mirrors Go `core/passage.Site.Link` and `ParseLink`. Both languages are
 * tested against `core/passage/testdata/links.json`, so a link has one spelling
 * whoever writes it.
 *
 * The words are content, so they travel in the fragment, which a browser sends
 * to no server. A page can still read it: a client that opens a link takes the
 * fragment out of the address before it reports the address anywhere.
 */

/** A place in a document, as a link names it. Mirrors Go `core/passage.Address`. */
export interface PassageLinkAddress {
  /** The document, by the name its project gives it. */
  doc: string;
  /** The block's key. Absent, the place is the whole document. */
  block?: string;
  /** The edition, by its key's text form. Absent, the document's own. */
  edition?: string;
  /** Exact words inside the edition. They need a block. */
  words?: string;
  /** Which time the edition says the words, counted from 1. Absent, the first. */
  occurrence?: number;
}

/** A place in a document, and where the document is served. */
export interface PassageLink extends PassageLinkAddress {
  /** The server's origin, `https://content.example.com`. Empty for a path read on its own. */
  server: string;
  /** The workspace's slug. */
  workspace: string;
  /** The project's id. */
  project: string;
  /** The stream. A link always names one. */
  stream: string;
}

// What encodeURIComponent leaves as it is and Go's url.QueryEscape does not.
const encodeValue = (value: string): string =>
  encodeURIComponent(value).replace(
    /[!'()*]/gu,
    (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`,
  );

// Go's url.PathEscape also leaves these as they are in a path segment.
const encodeSegment = (segment: string): string =>
  encodeValue(segment).replace(/%(24|26|2B|3A|3D|40)/gu, (escaped) => decodeURIComponent(escaped));

function encodePairs(pairs: [name: string, value: string | undefined][]): string {
  return pairs
    .filter(([, value]) => value)
    .map(([name, value]) => `${name}=${encodeValue(value!)}`)
    .join("&");
}

/**
 * The link that opens `at`. A part it leaves out is left out of the link. The
 * answer is empty when `at` names no server, workspace, project or document.
 */
export function passageLink(at: PassageLink): string {
  if (!at.server || !at.workspace || !at.project || !at.doc) return "";
  const path = [at.workspace, "p", at.project, "s", at.stream || "main", "at", ...at.doc.split("/")]
    .map(encodeSegment)
    .join("/");
  const query = encodePairs([
    ["block", at.block],
    ["edition", at.edition],
  ]);
  const fragment = encodePairs([
    ["words", at.words],
    ["occurrence", at.occurrence ? String(at.occurrence) : undefined],
  ]);
  return (
    `${at.server.replace(/\/+$/u, "")}/${path}` +
    (query && `?${query}`) +
    (fragment && `#${fragment}`)
  );
}

const PASSAGE_PATH = /^\/([^/]+)\/p\/([^/]+)\/s\/([^/]+)\/at(?:\/(.*))?$/u;

/**
 * Whether a path is where passage links are. It holds for a link that does not
 * read as one too, so a client can drop the fragment of every such address.
 */
export function isPassagePath(path: string): boolean {
  return PASSAGE_PATH.test(path);
}

function decodePairs(text: string): Map<string, string> {
  const pairs = new Map<string, string>();
  for (const pair of text.split("&")) {
    const eq = pair.indexOf("=");
    if (eq < 0) continue;
    const name = pair.slice(0, eq);
    if (!pairs.has(name)) {
      pairs.set(name, decodeURIComponent(pair.slice(eq + 1).replace(/\+/gu, " ")));
    }
  }
  return pairs;
}

/**
 * Reads a passage link, given whole or as a path with its query and fragment.
 * The answer is `undefined` for any other address, and for a link that does not
 * decode or that names words without the block they are in. The edition is given
 * as the link has it: whoever reads the place says whether there is one.
 */
export function parsePassageLink(link: string): PassageLink | undefined {
  const server = /^[a-z][a-z0-9+.-]*:\/\/[^/?#]+/iu.exec(link)?.[0] ?? "";
  const [address, fragment] = cut(link.slice(server.length), "#");
  const [path, query] = cut(address, "?");
  const parts = PASSAGE_PATH.exec(path);
  if (!parts?.[4]) return undefined;
  try {
    const [workspace = "", project = "", stream = "", doc = ""] = parts
      .slice(1)
      .map((part) => part.split("/").map(decodeURIComponent).join("/"));
    const asked = decodePairs(query);
    const exact = decodePairs(fragment);
    const block = asked.get("block");
    const edition = asked.get("edition");
    const words = exact.get("words");
    const occurrence = Number(exact.get("occurrence") || 0);
    if (words && !block) return undefined;
    if (!Number.isInteger(occurrence) || occurrence < 0 || (occurrence > 0 && !words)) {
      return undefined;
    }
    return {
      server,
      workspace,
      project,
      stream,
      doc,
      ...(block && { block }),
      ...(edition && { edition }),
      ...(words && { words }),
      ...(occurrence > 0 && { occurrence }),
    };
  } catch {
    return undefined; // a percent escape that does not decode
  }
}

function cut(text: string, mark: string): [before: string, after: string] {
  const at = text.indexOf(mark);
  return at < 0 ? [text, ""] : [text.slice(0, at), text.slice(at + 1)];
}
