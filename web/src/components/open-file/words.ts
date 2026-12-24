// The word rules a visitor holds a document to: the forms to use, which the
// document shows as terms, and the forms to avoid, which it reports.

export interface Word {
  use: string[];
  avoid: string[];
}

/** The forms a field names, separated by commas. */
export function parseForms(field: string): string[] {
  return field
    .split(",")
    .map((form) => form.trim())
    .filter((form, i, all) => form !== "" && all.indexOf(form) === i);
}

/** A word from the two fields of the form, or null when the first is empty. */
export function parseWord(use: string, avoid: string): Word | null {
  const word = { use: parseForms(use), avoid: parseForms(avoid) };
  return word.use.length > 0 ? word : null;
}

/** The list with the word added, in place of an earlier one for the same term. */
export function addWord(words: readonly Word[], word: Word): Word[] {
  const name = word.use[0].toLowerCase();
  return [...words.filter((w) => w.use[0].toLowerCase() !== name), word];
}
