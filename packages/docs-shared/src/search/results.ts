import { hasWord, titleBegins, titleFirst } from "./searchWords";

/** A page of the site, as pages.json lists it. */
export interface Page {
  /** The name Pagefind gives the page in its results. */
  id: string;
  title: string;
  href: string;
  section?: string;
  /** The page is about how the product is built. */
  internal?: boolean;
  /** The page has headings, so a result can link to its parts. */
  headings?: boolean;
}

/** What a result shows below its title. */
export interface PageText {
  /** Text of the page around the words, with the words in <mark>. */
  excerpt: string;
  parts: { title: string; href: string }[];
}

/** One result of Pagefind. Its text is in a file of its own. */
export interface Match {
  id: string;
  data(): Promise<MatchData>;
}
export interface MatchData {
  excerpt: string;
  sub_results: { title: string; url: string; locations: number[] }[];
}

/** The results that are not known from their title. */
export interface Answer {
  query: string;
  rows: Page[];
  /** No more rows come. */
  complete: boolean;
}

/** How many of the best pages a search puts in order, and how many it shows. */
const READ = 24;
export const SHOWN = 12;
const PARTS = 3;

/**
 * The pages whose title begins with the words, the shortest title first. They
 * are the first results, and the list of pages is enough to know them. The
 * pages about the internals are left to readResults, because they come last.
 */
export function titleResults(pages: Page[], query: string): Page[] {
  if (!query) return [];
  const begin = pages.filter((page) => !page.internal && titleBegins(page.title, query));
  return titleFirst(begin, query).slice(0, SHOWN);
}

/**
 * Reads what a search shows after the results of titleResults: the other pages,
 * and the text of all of them.
 *
 * A row that `showRows` got never moves and never goes away. So the order comes
 * from the list of pages, before any text is there. A row is given only with
 * its text, and only after every row above it.
 */
export async function readResults(
  query: string,
  pages: Page[],
  matches: Match[],
  showText: (id: string, text: PageText) => void,
  showRows: (answer: Answer) => void,
): Promise<void> {
  const byId = new Map(matches.map((match) => [match.id, match]));
  const titled = titleResults(pages, query);
  const others = inOrder(pages, matches.slice(0, READ), titled, query);
  const room = SHOWN - titled.length;

  const texts = titled.map(async (page) => {
    const text = await read(byId.get(page.id));
    if (text) showText(page.id, text);
  });

  const rows: Page[] = [];
  const reads = others.slice(0, room).map((page) => read(byId.get(page.id)));
  // An error ends the search at the first of them, so the others have no reader.
  for (const text of reads) text.catch(() => {});
  const below = async () => {
    for (let i = 0; i < reads.length; i++) {
      const text = await reads[i];
      if (text && hasWord(text.excerpt, query)) {
        rows.push(others[i]);
        showText(others[i].id, text);
        showRows({ query, rows: [...rows], complete: false });
      } else if (reads.length < others.length) {
        // The page has none of the words, so the next one gets its place.
        const next = read(byId.get(others[reads.length].id));
        next.catch(() => {});
        reads.push(next);
      }
    }
  };
  await Promise.all([...texts, below()]);
  showRows({ query, rows, complete: true });
}

/** The best matches without the pages already shown, those about the internals last. */
function inOrder(pages: Page[], best: Match[], shown: Page[], query: string): Page[] {
  const byId = new Map(pages.map((page) => [page.id, page]));
  const others = best
    .map((match) => byId.get(match.id))
    .filter((page) => page !== undefined && !shown.includes(page)) as Page[];
  return [
    ...others.filter((page) => !page.internal),
    ...titleFirst(
      others.filter((page) => page.internal),
      query,
    ),
  ];
}

async function read(match: Match | undefined): Promise<PageText | undefined> {
  if (!match) return undefined;
  const { excerpt, sub_results } = await match.data();
  return {
    excerpt,
    // The parts with the most matches. The first part can be the page itself,
    // which the title links to.
    parts: sub_results
      .filter((part) => part.url.includes("#"))
      .sort((a, b) => b.locations.length - a.locations.length)
      .slice(0, PARTS)
      .map((part) => ({ title: part.title, href: part.url })),
  };
}
