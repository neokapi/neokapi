/** Words of an English question that most pages have, or that no page has. */
const FILLER = new Set(
  "a an and are be can could do does for from how i in is it me my of on or our should that the there this to want we what when where which why will with would you your".split(
    " ",
  ),
);

/** Words readers bring from other tools, and the words these docs use for them. */
const SAME_AS: Record<string, string> = {
  glossary: "terms",
  glossaries: "terms",
  termbase: "terms",
  termbases: "terms",
  tm: "content memory",
  l10n: "translation",
  localisation: "translation",
  localization: "translation",
};

/**
 * The words to search for. Pagefind looks for pages with every word, so "how do
 * I add a language" is searched as "add language". A search of filler words
 * alone is left as it is.
 */
export function searchWords(typed: string): string {
  const words = typed.replace(/[?!]+/g, " ").trim().split(/\s+/);
  const kept = words.filter((word) => !FILLER.has(word.toLowerCase()));
  return (kept.length > 0 ? kept : words)
    .map((word) => SAME_AS[word.toLowerCase()] ?? word)
    .join(" ");
}

/**
 * Whether the excerpt marks one of the words. For a word that no page has,
 * Pagefind looks for ever shorter beginnings of it, down to one letter. Such a
 * result has nothing to do with the search. The first three letters are
 * compared, because an ending may differ: "languages" finds "language".
 */
export function hasWord(excerpt: string, query: string): boolean {
  const marked = [...excerpt.matchAll(/<mark>([\s\S]*?)<\/mark>/g)]
    .map((mark) => letters(mark[1]))
    .join(" ");
  return query.split(" ").some((word) => marked.includes(letters(word).slice(0, 3)));
}

/** Whether a title begins with the words searched for. */
export function titleBegins(title: string, query: string): boolean {
  return searchWords(title).toLowerCase().startsWith(query.toLowerCase());
}

/**
 * The results with the pages first whose title begins with the words searched
 * for, the shortest title first: "install" lists the page "Installation" before
 * "kapi plugin install". The other results keep their order.
 */
export function titleFirst<T extends { title: string }>(results: T[], query: string): T[] {
  const begins = (result: T) => titleBegins(result.title, query);
  return [
    ...results.filter(begins).sort((a, b) => a.title.length - b.title.length),
    ...results.filter((result) => !begins(result)),
  ];
}

function letters(text: string): string {
  return text.toLowerCase().replace(/[^\p{L}\p{N}]/gu, "");
}
