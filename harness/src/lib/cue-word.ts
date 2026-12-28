/** A word as cues compare it: lower case, without the punctuation around it. */
export function cueWord(word: string): string {
  return word.toLowerCase().replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, "");
}
