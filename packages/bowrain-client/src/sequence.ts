/**
 * The most pairs of elements a comparison weighs, about two texts of a thousand
 * words with nothing in common at either end. Between longer ones, only the
 * common start and the common end count as shared.
 */
const MOST = 4_000_000;

/**
 * The elements two sequences share in the same order, as many as can be, each
 * as its index in one and in the other.
 */
export function commonPairs(a: readonly string[], b: readonly string[]): [number, number][] {
  const start: [number, number][] = [];
  while (start.length < a.length && start.length < b.length) {
    const i = start.length;
    if (a[i] !== b[i]) break;
    start.push([i, i]);
  }
  const from = start.length;
  const end: [number, number][] = [];
  let n = a.length;
  let m = b.length;
  while (n > from && m > from && a[n - 1] === b[m - 1]) end.push([--n, --m]);
  return [...start, ...longest(a, b, from, n, m), ...end.reverse()];
}

/** The longest common subsequence of a[from..n] and b[from..m]. */
function longest(
  a: readonly string[],
  b: readonly string[],
  from: number,
  n: number,
  m: number,
): [number, number][] {
  const rows = n - from;
  const cols = m - from;
  if (rows * cols === 0 || rows * cols > MOST) return [];
  // length[i * width + j] is the common length of a[from+i..n] and b[from+j..m].
  const width = cols + 1;
  const length = new Uint32Array((rows + 1) * width);
  for (let i = rows - 1; i >= 0; i--) {
    for (let j = cols - 1; j >= 0; j--) {
      length[i * width + j] =
        a[from + i] === b[from + j]
          ? length[(i + 1) * width + j + 1] + 1
          : Math.max(length[(i + 1) * width + j], length[i * width + j + 1]);
    }
  }
  const pairs: [number, number][] = [];
  let i = 0;
  let j = 0;
  while (i < rows && j < cols) {
    if (a[from + i] === b[from + j]) pairs.push([from + i++, from + j++]);
    else if (length[(i + 1) * width + j] >= length[i * width + j + 1]) i++;
    else j++;
  }
  return pairs;
}
