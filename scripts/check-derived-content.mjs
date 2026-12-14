#!/usr/bin/env node
//
// Guard: a derived artifact is committable only when what was written in it is
// sound.
//
// Every check between the loop and production used to classify *which* files a
// convergence run touched. That predicate cannot see a run that wrote the wrong
// content to the right files, and twice it did not: a return leg wrote
// structurally corrupt Norwegian into the narration sidecars, and a placeholder
// that lost its hole shipped a sentence with a gap where a count, a name or a
// link belongs. Both runs moved exactly the files a convergence run is supposed
// to move, so every file-shaped gate agreed.
//
// This reads the artifacts instead. Three questions, each answerable from the
// artifact and the document it derives from, and none of them a coverage bar:
//
//   parses        — a JSON artifact must parse. A target the runtime cannot
//                   read is not partial coverage, it is a broken surface.
//   placeholders  — a leaf must carry exactly the interpolation placeholders
//                   its source carries. A target missing one renders a hole; a
//                   target with an extra one shows a literal brace to a reader.
//   identifiers   — a leaf the recipe does not declare translatable must be the
//                   source's own bytes. `id: discover` translated to
//                   `id: oppdag` is not drift, it is an identifier the harness
//                   matches an overlay by, rewritten into something that matches
//                   nothing.
//
// What it deliberately never asserts: coverage. A leaf absent from the target,
// or equal to its source, is pending work — the normal state this loop exists to
// absorb (CLAUDE.md, "Target-language drift must never block the build"). Only a
// leaf that IS there and is wrong is refused.
//
// The narration sidecars are checked by the same rules as everything else. They
// were exempted from the byte gate for a good reason — the target tier cannot be
// reproduced byte for byte by a checkout with no server — and that reason says
// nothing about whether their structure survived, which is what travelled
// through the exemption.
//
// Usage:
//     node scripts/check-derived-content.mjs <lang> <target>:<reference>...
//     node scripts/check-derived-content.mjs <lang> --only <path> ... <pair>...
//     node scripts/check-derived-content.mjs <lang> --hold-back <pair>...
//     node scripts/check-derived-content.mjs --self-test
//
// `--only` restricts the walk to the named artifacts, which is how the erasure
// gate asks about exactly what a run wrote.
//
// `--hold-back` removes the defective leaves instead of reporting them, so a
// run delivers the rest of what it wrote. It edits the artifacts, so only the
// gate on the return leg passes it; every other caller is a reading.
//
// Run it through `make l10n-content-check` (the whole committed tier) or
// `scripts/check-loop-output.sh` (what a run wrote).

import { existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const DEMO_DIR = "harness/demos";

// ── what the recipe declares translatable ────────────────────────────────────
//
// Read from kapi.yaml at run time. The narration sidecars take the
// `key_path_patterns` of the item that reads `harness/demos/*/demo.yaml`, merged
// over `defaults.formats.yaml.config` the way the engine merges a format's
// defaults with an item's own config. The engine catalog takes the
// `extraction_rules` of the item that reads `core/i18n/builtins/metadata.json`.
// A leaf outside either is a machine identifier the target must carry through.

const RECIPE = "kapi.yaml";
const ENGINE_SOURCE = "core/i18n/builtins/metadata.json";
const DEMO_SOURCE = `${DEMO_DIR}/*/demo.yaml`;

/**
 * What kapi.yaml declares translatable on the two surfaces measured by rule: a
 * predicate over the engine catalog's dotted key paths, and the leaf key names
 * a narration sidecar may rewrite. Either is `null` when every leaf is prose.
 * A recipe that declares neither item throws, because a gate that cannot read
 * the rule would pass every translated identifier.
 */
function translatableRules(recipeText) {
  const recipe = parseYAML(recipeText) ?? {};
  const engine = recipeItem(recipe, ENGINE_SOURCE);
  if (engine === null) throw new Error(`${RECIPE} declares no content item for ${ENGINE_SOURCE}`);
  const demo = recipeItem(recipe, DEMO_SOURCE);
  if (demo === null) throw new Error(`${RECIPE} declares no content item for ${DEMO_SOURCE}`);
  return {
    engine: keyRule(readerConfig(recipe, engine, "json")),
    demo: leafKeys(readerConfig(recipe, demo, "yaml").key_path_patterns),
  };
}

/** The content item whose collection base and path spell `file`, or null. */
function recipeItem(recipe, file) {
  for (const collection of recipe.collections ?? []) {
    for (const item of collection?.content ?? []) {
      if ([collection.base, item?.path].filter(Boolean).join("/") === file) return item;
    }
  }
  return null;
}

/** An item's reader config: its format's defaults, then the item's own keys. */
function readerConfig(recipe, item, fallbackFormat) {
  const name = item.format?.name ?? fallbackFormat;
  return { ...(recipe.defaults?.formats?.[name]?.config ?? {}), ...(item.format?.config ?? {}) };
}

/**
 * The leaves a JSON reader config names: `extraction_rules` when it is set,
 * otherwise every leaf less `exceptions`, or only `exceptions` when
 * `extract_all_pairs` is off. The rule is tested against the dotted key path, so
 * an alternative such as `enumDescriptions\.[^.]+$` reaches the leaf it names.
 */
function keyRule(config) {
  const rules = config.extraction_rules ? new RegExp(config.extraction_rules) : null;
  const exceptions = config.exceptions ? new RegExp(config.exceptions) : null;
  if (rules) return (keyPath) => rules.test(keyPath);
  if (config.extract_all_pairs !== false) {
    return exceptions ? (keyPath) => !exceptions.test(keyPath) : null;
  }
  return exceptions ? (keyPath) => exceptions.test(keyPath) : () => false;
}

/** The leaf key names a list of YAML key path patterns selects, or null for all. */
function leafKeys(patterns) {
  if (!Array.isArray(patterns) || patterns.length === 0) return null;
  const leaves = patterns.map((pattern) => String(pattern).split(".").pop());
  return leaves.some((leaf) => leaf.includes("*")) ? null : new Set(leaves);
}

// ── the recipe's YAML ────────────────────────────────────────────────────────

const MAPPING_ENTRY = /^("(?:[^"\\]|\\.)*"|'(?:[^']|'')*'|[^\s"'#?:,[\]{}][^:]*?)\s*:(?:\s+(.*))?$/;

/**
 * Parse the YAML subset a recipe is written in: block mappings and sequences,
 * plain and quoted scalars, flow sequences of scalars, and comments. A block
 * scalar is read as its raw text. Anchors, aliases, tags and flow mappings
 * throw, so a recipe that grows past the subset fails the gate by name.
 */
function parseYAML(text) {
  const lines = text.split(/\r?\n/);
  let i = 0;

  const indentOf = (line) => /^ */.exec(line)[0].length;
  const bodyOf = (line) => stripComment(line).trim();
  const isItem = (body) => body === "-" || body.startsWith("- ");
  const fail = (why) => {
    throw new Error(`YAML line ${i + 1}: ${why}`);
  };
  const skipBlank = () => {
    while (i < lines.length && bodyOf(lines[i]) === "") i++;
  };

  function node(minIndent) {
    skipBlank();
    if (i >= lines.length || indentOf(lines[i]) < minIndent) return null;
    const indent = indentOf(lines[i]);
    return isItem(bodyOf(lines[i])) ? sequence(indent) : mapping(indent);
  }

  function sequence(indent) {
    const out = [];
    for (skipBlank(); i < lines.length; skipBlank()) {
      const line = lines[i];
      const body = bodyOf(line);
      if (indentOf(line) !== indent || !isItem(body)) break;
      const rest = body.slice(1).trimStart();
      if (rest === "") {
        i++;
        out.push(node(indent + 1));
      } else if (MAPPING_ENTRY.test(rest)) {
        // `- key: value` opens a mapping at the column its first key sits in.
        const column = line.length - line.slice(indent + 1).trimStart().length;
        lines[i] = " ".repeat(column) + line.slice(column);
        out.push(mapping(column));
      } else {
        i++;
        out.push(scalar(rest));
      }
    }
    return out;
  }

  function mapping(indent) {
    const out = {};
    for (skipBlank(); i < lines.length; skipBlank()) {
      const line = lines[i];
      const body = bodyOf(line);
      const at = indentOf(line);
      if (at < indent || (at === indent && isItem(body))) break;
      if (at > indent) fail("unexpected indentation");
      const entry = MAPPING_ENTRY.exec(body);
      if (!entry) fail(`expected a mapping entry, got ${JSON.stringify(body)}`);
      const key = /^["']/.test(entry[1]) ? scalar(entry[1]) : entry[1];
      const value = (entry[2] ?? "").trim();
      i++;
      if (/^[|>][-+]?\d*$/.test(value)) {
        const block = [];
        while (i < lines.length && (lines[i].trim() === "" || indentOf(lines[i]) > indent)) {
          block.push(lines[i++]);
        }
        out[key] = block.join("\n");
      } else if (value !== "") {
        out[key] = scalar(value);
      } else {
        skipBlank();
        const next = lines[i] ?? "";
        const opens =
          i < lines.length &&
          (indentOf(next) > indent || (indentOf(next) === indent && isItem(bodyOf(next))));
        out[key] = opens ? node(indent) : null;
      }
    }
    return out;
  }

  return node(0);
}

/** A line with its trailing comment removed; a `#` inside quotes is text. */
function stripComment(line) {
  let quote = "";
  for (let k = 0; k < line.length; k++) {
    const ch = line[k];
    if (quote === '"') {
      if (ch === "\\") k++;
      else if (ch === '"') quote = "";
    } else if (quote === "'") {
      if (ch === "'") quote = "";
    } else if ((ch === '"' || ch === "'") && (k === 0 || /[\s:[{,-]/.test(line[k - 1]))) {
      quote = ch;
    } else if (ch === "#" && (k === 0 || /\s/.test(line[k - 1]))) {
      return line.slice(0, k);
    }
  }
  return line;
}

/** One YAML scalar or flow sequence of scalars. */
function scalar(raw) {
  const value = raw.trim();
  if (value.startsWith('"')) return JSON.parse(value);
  if (value.startsWith("'")) return value.slice(1, -1).replaceAll("''", "'");
  if (value.startsWith("[")) {
    if (!value.endsWith("]")) throw new Error(`unterminated flow sequence: ${value}`);
    const inner = value.slice(1, -1).trim();
    return inner === "" ? [] : splitFlow(inner).map(scalar);
  }
  if (/^[{&*!]/.test(value)) throw new Error(`YAML outside the recipe subset: ${value}`);
  if (value === "true" || value === "false") return value === "true";
  if (value === "null" || value === "~") return null;
  if (/^-?\d+(\.\d+)?$/.test(value)) return Number(value);
  return value;
}

/** The items of a flow sequence's body, split on commas outside quotes. */
function splitFlow(inner) {
  const parts = [];
  let quote = "";
  let start = 0;
  for (let k = 0; k < inner.length; k++) {
    const ch = inner[k];
    if (quote) {
      if (ch === quote) quote = "";
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === ",") {
      parts.push(inner.slice(start, k));
      start = k + 1;
    }
  }
  parts.push(inner.slice(start));
  return parts;
}

/**
 * Placeholder tokens: braced parameters and KBF runtime-projection markup
 * (`{count}`, `{=m0}`, `{/=m0}`) plus printf verbs. The braced form is
 * deliberately narrow — an identifier, optionally prefixed by the projection
 * markers — because CLI help quotes JSON, and a translated word inside
 * `{"reason":"findings"}` is prose, not a placeholder that moved.
 *
 * The same expression `scripts/l10n-loop-report.mjs` reports on, so the gate and
 * the report cannot disagree about what a placeholder is.
 *
 * A printf verb whose flags hold a space (`% d`) is a verb only when no letter
 * or digit follows it: "15% eller" and "50% of" are prose, where `% e` and
 * `% o` would otherwise read as verbs the translation dropped or invented.
 */
const TOKEN = /\{\/?=?[A-Za-z_][A-Za-z0-9_.-]*\}|%(?:[-+#0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%]|[-+#0]* [-+ #0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%](?![\p{L}\p{N}]))/gu;

function tokens(text) {
  return (text.match(TOKEN) ?? []).sort();
}

/**
 * ICU MessageFormat chooses between sub-messages, and how many times a
 * placeholder occurs inside one is a property of the language: Norwegian writes
 * two branches where Polish writes four. So a message carrying a picker is
 * compared by the set of argument names it mentions rather than by occurrence
 * count — the same distinction `core/tools/placeholders.go` draws, which is what
 * #2020 settled.
 */
const ICU_PICKER = /\{\s*[A-Za-z_][A-Za-z0-9_.-]*\s*,\s*(plural|select|selectordinal)\s*[,}]/;

function hasPicker(text) {
  return ICU_PICKER.test(text);
}

/**
 * What a picker message is compared on: the picker's own head (`{n, plural`),
 * the KBF runtime-projection markers, and the interpolation styles ICU steps
 * over as text. All three are unambiguous inside a message.
 *
 * A bare `{name}` inside a picker is not, and is deliberately left out: in
 * `{gender, select, male {he} other {they}}` the sub-message bodies are spelled
 * exactly like arguments, and telling them apart needs the ICU parse the loop
 * already runs — `core/icu` behind the `placeholder-check` tool the recipe
 * binds, which reports a dropped argument as a critical finding at convergence
 * time. A guard that guessed here would refuse correct plurals, which is the
 * defect #2020 was.
 */
const PICKER_HEAD = /\{\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*,\s*(?:plural|select|selectordinal)\b/g;
const MARKER = /\{\/?=m\d+\}/g;
const PRINTF = /%(?:[-+#0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%]|[-+#0]* [-+ #0]*[0-9.*]*[sdvqxXofFeEgGtTcpbU%](?![\p{L}\p{N}]))/gu;

function matchSet(re, text) {
  return [...new Set([...text.matchAll(re)].map((m) => m[0]))].sort();
}

/** What a picker message owes its source, order and occurrence count removed. */
function pickerTokens(text) {
  return [...matchSet(PICKER_HEAD, text), ...matchSet(MARKER, text), ...matchSet(PRINTF, text)]
    .sort();
}

/**
 * The plural categories a language has, and other, or null when the runtime's
 * CLDR data does not describe it.
 */
function languageForms(lang) {
  let known = [];
  try {
    known = Intl.PluralRules.supportedLocalesOf([lang.replaceAll("_", "-")]);
  } catch {
    return null;
  }
  if (known.length === 0) return null;
  return new Set([...new Intl.PluralRules(known[0]).resolvedOptions().pluralCategories, "other"]);
}

/** The index of the brace that closes the one at start, or the end of the text. */
function closingBrace(text, start) {
  let depth = 0;
  for (let i = start; i < text.length; i++) {
    if (text[i] === "{") depth++;
    else if (text[i] === "}" && --depth === 0) return i;
  }
  return text.length;
}

const PICKER_OPEN = /^\s*[A-Za-z_][A-Za-z0-9_.-]*\s*,\s*(plural|select|selectordinal)\s*,/;

/**
 * A message with each plural cut to the categories in `keep`: the branches a
 * translation in that language owes. Select and selectordinal branches are
 * kept, and every kept branch is cut in turn.
 */
function cutPlurals(text, keep) {
  let out = "";
  let i = 0;
  while (i < text.length) {
    if (text[i] !== "{") {
      out += text[i++];
      continue;
    }
    const end = closingBrace(text, i);
    const inner = text.slice(i + 1, end);
    const head = PICKER_OPEN.exec(inner);
    if (!head) {
      out += text.slice(i, end + 1);
      i = end + 1;
      continue;
    }
    let rest = "";
    let j = head[0].length;
    while (j < inner.length) {
      const open = inner.indexOf("{", j);
      if (open === -1) break;
      const key = inner.slice(j, open).trim();
      const close = closingBrace(inner, open);
      const body = inner.slice(open + 1, close);
      if (head[1] !== "plural" || key.startsWith("offset:") || keep.has(key)) {
        rest += ` ${key} {${cutPlurals(body, keep)}}`;
      }
      j = close + 1;
    }
    out += `{${head[0]}${rest}}`;
    i = end + 1;
  }
  return out;
}

/**
 * The source as a translation into `lang` is held to it: each plural cut to
 * the categories the language has, and other. Japanese has other alone, so a
 * marker the source keeps only in `one` is not owed in Japanese, while
 * Norwegian owes it whether or not its translation writes `one`. A language
 * the runtime's CLDR data does not describe owes every form. The change
 * service's code guard and `neokapi-i18n compile` hold a translation to the
 * same forms.
 */
function heldToLanguage(source, lang) {
  if (!lang || !hasPicker(source)) return source;
  const keep = languageForms(lang);
  return keep ? cutPlurals(source, keep) : source;
}

/**
 * Whether a translation carries its source's placeholders, and what it lost or
 * invented when it does not. With `lang`, a source plural is held to that
 * language's categories (`heldToLanguage`).
 */
function placeholderDelta(fullSource, target, lang) {
  const source = heldToLanguage(fullSource, lang);
  const counted = !hasPicker(source) && !hasPicker(target);
  const want = counted ? tokens(source) : pickerTokens(source);
  const got = counted ? tokens(target) : pickerTokens(target);
  if (want.join(" ") === got.join(" ")) return null;

  const rest = [...got];
  const missing = [];
  for (const token of want) {
    const at = rest.indexOf(token);
    if (at === -1) missing.push(token);
    else rest.splice(at, 1);
  }
  const made = madePickers(source, target, rest);
  const extra = rest.filter((token) => !made.has(token));
  // A flat source is unambiguous about its arguments, so a translation that
  // made it a picker still owes each one it did not pick on.
  if (made.size > 0) {
    const targetTokens = new Set(tokens(target));
    const picked = new Set([...made].map((head) => `{${HEAD_ARG.exec(head)[1]}}`));
    for (const token of new Set(tokens(source))) {
      if (!picked.has(token) && !targetTokens.has(token)) missing.push(token);
    }
  }
  if (missing.length === 0 && extra.length === 0) return null;
  return { missing, extra };
}

/** The argument a picker head opens on: `{count, plural` names `count`. */
const HEAD_ARG = /^\{\s*([A-Za-z_][A-Za-z0-9_.-]*)/;

/**
 * The picker heads a translation opened on an argument its source has as a
 * plain placeholder, from the heads the source does not account for. A flat
 * `{count} files` may be translated as `{count, plural, one {# fil} other {#
 * filer}}`: the editor's Make plural writes exactly that, because the
 * translation's language needs the categories the source's did not. Only a
 * flat source makes one: a source picker's head is owed as it stands.
 */
function madePickers(source, target, heads) {
  if (hasPicker(source)) return new Set();
  const plain = new Set(tokens(source));
  return new Set(
    heads.filter((token) => {
      const arg = token.includes(",") ? HEAD_ARG.exec(token)?.[1] : undefined;
      return arg !== undefined && plain.has(`{${arg}}`);
    }),
  );
}

/**
 * Markup a translation must carry over from its source unchanged: template
 * actions (`{{.Link}}`, which the mailer executes with text/template at send
 * time), HTML tags with their attribute names and the values of the
 * attributes that point somewhere or run something, and URLs. A translation
 * pulled into a build is not read by a person first, so this is what stops a
 * reworded sentence from also carrying a link, a tag or a template action its
 * source never had. Translatable attribute values (alt, title) may differ;
 * their names may not.
 */
// A template action holds no braces of its own, which is what tells it from
// ICU's nested `{{count} items}`.
const ACTION = /\{\{[^{}]*\}\}/g;
const TAG = /<(\/?)([A-Za-z][A-Za-z0-9-]*)((?:\s+[^\s=>/]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?)*)\s*\/?>/g;
const ATTR = /([^\s=>/]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s>]+))?/g;
const LOCATING_ATTR = /^(href|src|srcset|action|formaction|xlink:href|style)$|^on/i;
const LINK = /\b(?:https?:\/\/|mailto:|tel:)[^\s"'<>)\]]+/gi;

function tagToken(close, name, attrs) {
  const kept = [];
  for (const m of attrs.matchAll(ATTR)) {
    const attr = m[1].toLowerCase();
    const value = m[2] === undefined ? "" : m[2].replace(/^["']|["']$/g, "");
    kept.push(LOCATING_ATTR.test(attr) ? `${attr}=${value}` : attr);
  }
  return `<${close}${name.toLowerCase()}${kept.length ? " " + kept.sort().join(" ") : ""}>`;
}

function markupTokens(text) {
  const out = [];
  for (const m of text.matchAll(ACTION)) out.push(m[0].replace(/\s+/g, " "));
  for (const m of text.matchAll(TAG)) out.push(tagToken(m[1], m[2], m[3]));
  // Sentence punctuation after a link belongs to the sentence.
  for (const m of text.matchAll(LINK)) out.push(m[0].replace(/[.,;:!?]+$/, ""));
  return out.sort();
}

/**
 * The pseudo-locale's accented letters mapped back to plain ones, and its
 * bracket marks dropped. Several catalogs are measured against `qps.json`,
 * whose URLs read `ĥţţþš://…`, and markup is compared on what the source
 * says before the pseudo pass decorated it.
 */
const PSEUDO_LETTERS = { þ: "p", Þ: "P", ƃ: "b", ƒ: "f", đ: "d", Đ: "D", ø: "o", Ø: "O", ı: "i", ł: "l", Ł: "L" };

function depseudo(text) {
  return text
    .replace(/▒ ?/g, "")
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/[þÞƃƒđĐøØıłŁ]/g, (c) => PSEUDO_LETTERS[c]);
}

/**
 * Whether a translation carries exactly its source's markup, and what it lost
 * or added when it does not. A picker message repeats markup per branch, so it
 * is compared by set, as placeholders are.
 */
function markupDelta(source, target) {
  const picked = hasPicker(source) || hasPicker(target);
  const want = picked ? [...new Set(markupTokens(source))].sort() : markupTokens(source);
  const got = picked ? [...new Set(markupTokens(target))].sort() : markupTokens(target);
  if (want.join("\n") === got.join("\n")) return null;
  const rest = [...got];
  const missing = [];
  for (const token of want) {
    const at = rest.indexOf(token);
    if (at === -1) missing.push(token);
    else rest.splice(at, 1);
  }
  if (missing.length === 0 && rest.length === 0) return null;
  return { missing, extra: rest };
}

/**
 * Defects in one rendered email template, measured against the English
 * render beside it. The mailer executes the file as a template, so it must
 * carry the same actions, tags and links; only the words between them differ.
 * A defect here cannot be held back leaf by leaf, so it refuses the run.
 */
function checkMailTemplate(target, reference) {
  let source;
  let text;
  try {
    source = readFileSync(reference, "utf8");
    text = readFileSync(target, "utf8");
  } catch (err) {
    return [{ target, key: "", kind: "reference-unreadable", detail: String(err.message ?? err) }];
  }
  const delta = markupDelta(source, text);
  return delta ? [{ target, key: "", kind: "markup", detail: describeDelta(delta) }] : [];
}

const MAIL_DIR = "bowrain/mailer/templates";

/** Each rendered email template of the language, beside its English render. */
function mailPairs(lang) {
  const dir = join(MAIL_DIR, lang);
  if (!existsSync(dir)) return [];
  return readdirSync(dir)
    .filter((name) => name.endsWith(".html"))
    .map((name) => [join(dir, name), join(MAIL_DIR, name)]);
}

// ── documents ────────────────────────────────────────────────────────────────

/** Every string leaf of a parsed JSON document, as key path → text. */
function leaves(node, prefix, out) {
  if (typeof node === "string") {
    out.set(prefix, node);
  } else if (Array.isArray(node)) {
    node.forEach((v, i) => leaves(v, `${prefix}[${i}]`, out));
  } else if (node !== null && typeof node === "object") {
    for (const [k, v] of Object.entries(node)) leaves(v, prefix ? `${prefix}.${k}` : k, out);
  }
  return out;
}

/**
 * Scalars of a YAML document as (key name, value) in document order.
 *
 * A reader rather than a parser, and that is the point: the guard has to run in
 * a bare checkout with no package installed, so it may not import one. What it
 * needs is narrower than YAML — the key a scalar sits under and the bytes of
 * that scalar — and the documents it reads are written by kapi's own YAML
 * writer, which reconstructs them from the master's bytes. A sequence item takes
 * the key of the mapping that owns it, which is what makes `aspects:` answerable
 * without tracking indices.
 *
 * Block scalars are read whole, so a translated `command: |` block is a value
 * like any other rather than lines the scan steps over.
 */
function yamlScalars(text) {
  const lines = text.split("\n");
  const out = [];
  const stack = []; // { indent, key }
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.trim() === "" || /^\s*#/.test(line)) continue;

    const indentMatch = /^(\s*)/.exec(line);
    let indent = indentMatch[1].length;
    let rest = line.slice(indent);

    // `- ` opens a sequence item; `- key: value` opens a mapping inside one.
    while (rest.startsWith("- ") || rest === "-") {
      indent += 2;
      rest = rest.slice(2);
      if (rest.trim() === "") break;
    }

    const kv = /^([A-Za-z_][A-Za-z0-9_-]*):(?:\s(.*))?$/.exec(rest);
    if (kv) {
      const key = kv[1];
      while (stack.length > 0 && stack[stack.length - 1].indent >= indent) stack.pop();
      const value = kv[2] === undefined ? "" : kv[2];
      if (value === "") {
        stack.push({ indent, key });
        continue;
      }
      if (/^[|>][-+]?\d*$/.test(value.trim())) {
        const block = [];
        while (i + 1 < lines.length) {
          const next = lines[i + 1];
          if (next.trim() !== "" && /^(\s*)/.exec(next)[1].length <= indent) break;
          block.push(next);
          i++;
        }
        out.push({ key, value: block.join("\n").trimEnd() });
        continue;
      }
      out.push({ key, value: value.trim() });
      continue;
    }

    // A bare sequence scalar belongs to the mapping key above it.
    if (rest.trim() !== "" && stack.length > 0) {
      out.push({ key: stack[stack.length - 1].key, value: rest.trim() });
    }
  }
  return out;
}

/** key name → the multiset of values a document gives it. */
function valuesByKey(scalars) {
  const out = new Map();
  for (const { key, value } of scalars) {
    const counts = out.get(key) ?? new Map();
    counts.set(value, (counts.get(value) ?? 0) + 1);
    out.set(key, counts);
  }
  return out;
}

function readJSON(path) {
  return JSON.parse(readFileSync(path, "utf8"));
}

// ── holding a leaf back ──────────────────────────────────────────────────────
//
// A defective leaf is removed from the artifact rather than failing the run
// that produced it. Every runtime that reads this tier falls back to the source
// string for a key it cannot find, so a leaf that is gone reads as the pending
// work it is: `dict[hash] ?? fallback` in the React runtime, with the English
// source compiled into the bundle beside the call; a gettext miss returning the
// msgid for the Go catalogs; the `en` subject for the mailer. Writing an empty
// string instead would render a blank element, because the React runtime
// separates absent from empty and only absent falls back.
//
// The bytes are edited in place instead of the document being parsed and
// written back. `core/i18n/catalogs/*.json` and `host/i18n/catalogs/*.json`
// escape `/` as `\/`, so a round trip through `JSON.parse` rewrites every line
// carrying one and a single withheld leaf arrives as a rewritten file.

/**
 * Every string leaf of a raw JSON document as key path → the span of the member
 * that carries it, measured in bytes of the text it was read from.
 */
function leafSpans(text) {
  return memberSpans(text).leaves;
}

/**
 * Every member of a raw JSON document's objects and arrays, as key path → its
 * span and the path of the container that holds it (`members`), and the string
 * leaves among them as key path → span (`leaves`).
 */
function memberSpans(text) {
  const out = new Map();
  const members = new Map();
  let i = 0;

  const ws = () => {
    while (i < text.length && /\s/.test(text[i])) i++;
  };

  function str() {
    const start = i;
    i++;
    while (i < text.length) {
      if (text[i] === "\\") {
        i += 2;
        continue;
      }
      if (text[i] === '"') {
        i++;
        break;
      }
      i++;
    }
    return JSON.parse(text.slice(start, i));
  }

  function value(path) {
    ws();
    const ch = text[i];
    if (ch === '"') {
      const start = i;
      str();
      return { string: true, start, end: i };
    }
    if (ch === "{") return container(path, "}", true);
    if (ch === "[") return container(path, "]", false);
    const start = i;
    while (i < text.length && !/[,}\]\s]/.test(text[i])) i++;
    return { string: false, start, end: i };
  }

  function container(path, close, keyed) {
    const start = i;
    i++;
    ws();
    if (text[i] === close) {
      i++;
      return { string: false, start, end: i };
    }
    for (let n = 0; ; n++) {
      ws();
      const memberStart = i;
      let child;
      if (keyed) {
        const key = str();
        ws();
        i++; // the colon
        child = path ? `${path}.${key}` : key;
      } else {
        child = `${path}[${n}]`;
      }
      const v = value(child);
      members.set(child, { memberStart, memberEnd: i, parent: path });
      if (v.string) out.set(child, { memberStart, memberEnd: i });
      ws();
      if (text[i] === ",") {
        i++;
        continue;
      }
      if (text[i] !== close) throw new Error(`unexpected ${JSON.stringify(text[i])} at ${i}`);
      i++;
      break;
    }
    return { string: false, start, end: i };
  }

  value("");
  return { leaves: out, members };
}

/**
 * The document with one string leaf removed, or null when removing it is not
 * what holding it back would mean: the document does not carry that leaf, or it
 * is the only leaf there is. An artifact that lost every leaf is an erasure
 * rather than a target that falls back, which is the reading
 * `make l10n-collapse-check` already refuses.
 */
function exciseLeaf(text, keyPath) {
  let spans;
  try {
    spans = memberSpans(text);
  } catch {
    return null;
  }
  if (spans.leaves.size <= 1 || !spans.leaves.has(keyPath)) return null;

  // A leaf that is the only member of its object takes the object with it, and
  // so on up: the Go catalogs hold each flag's text as `"flag": {"usage": "…"}`,
  // and an empty object left behind would be a key that holds nothing.
  let path = keyPath;
  for (;;) {
    const next = exciseMember(text, spans.members.get(path));
    if (next !== null) return next;
    path = spans.members.get(path).parent;
    if (path === "" || !spans.members.has(path)) return null;
  }
}

/**
 * The document without the member at span, with the comma that joined it to a
 * sibling, or null when the member has no sibling to take a comma from.
 */
function exciseMember(text, span) {
  const { memberStart, memberEnd } = span;

  // The member and the comma that joins it to the next one, so the line it sat
  // on goes with it.
  let after = memberEnd;
  while (after < text.length && /\s/.test(text[after])) after++;
  if (text[after] === ",") {
    let end = after + 1;
    while (end < text.length && /[ \t]/.test(text[end])) end++;
    if (text[end] === "\n") end++;
    let start = memberStart;
    while (start > 0 && /[ \t]/.test(text[start - 1])) start--;
    return text.slice(0, start) + text.slice(end);
  }

  // The last member of its object carries no comma of its own, so the one
  // before it is what has to go.
  let before = memberStart;
  while (before > 0 && /\s/.test(text[before - 1])) before--;
  if (text[before - 1] === ",") return text.slice(0, before - 1) + text.slice(memberEnd);
  return null;
}

/**
 * Whether a defect is one leaf of a JSON artifact, which is what can be held
 * back. The artifact-level kinds name no leaf to remove, and a narration
 * sidecar overlays its master scene for scene, so removing a scalar from one
 * breaks the structure check by construction.
 */
const HOLDABLE_KINDS = new Set(["placeholder", "markup", "identifier", "invented"]);

function holdable(defect) {
  return HOLDABLE_KINDS.has(defect.kind) && defect.target.endsWith(".json");
}

/**
 * Remove every defective leaf the artifacts can give up, and report what was
 * withheld and what is left. A defect that cannot be held back stays a defect,
 * so a run carrying one still refuses.
 */
function holdBack(defects) {
  const withheld = [];
  const remaining = [];
  const byTarget = new Map();
  for (const defect of defects) {
    if (!holdable(defect)) {
      remaining.push(defect);
      continue;
    }
    byTarget.set(defect.target, [...(byTarget.get(defect.target) ?? []), defect]);
  }

  for (const [target, list] of byTarget) {
    let text;
    try {
      text = readFileSync(target, "utf8");
    } catch {
      remaining.push(...list);
      continue;
    }
    const held = [];
    for (const defect of list) {
      const next = exciseLeaf(text, defect.key);
      if (next === null) {
        remaining.push(defect);
        continue;
      }
      text = next;
      held.push(defect);
    }
    if (held.length === 0) continue;
    writeFileSync(target, text);
    withheld.push(...held);
  }
  return { withheld, remaining };
}

// ── the checks ───────────────────────────────────────────────────────────────

/**
 * Which leaves of a JSON target the recipe declares translatable. `null` means
 * every leaf is — the surfaces whose whole document is extracted.
 */
function jsonTranslatable(target, rules) {
  if (/(^|\/)core\/i18n\/catalogs\/[^/]+\.json$/.test(target)) return rules.engine;
  return null;
}

/** Defects in one JSON artifact, measured against the document it derives from. */
function checkJSON(target, reference, rules, lang) {
  const defects = [];
  let doc;
  try {
    doc = readJSON(target);
  } catch (err) {
    return [{ target, key: "", kind: "unparseable", detail: String(err.message ?? err) }];
  }
  let ref;
  try {
    ref = readJSON(reference);
  } catch (err) {
    return [{ target, key: "", kind: "reference-unreadable", detail: String(err.message ?? err) }];
  }

  const refLeaves = leaves(ref, "", new Map());
  const tgtLeaves = leaves(doc, "", new Map());
  const translatable = jsonTranslatable(target, rules);
  // A surface measured against its source document mirrors that document's
  // shape, so a leaf the source does not have is structure the target invented.
  // A surface measured against the `qps` probe is keyed by the hash of its
  // source string: a key the probe no longer carries is a string that left the
  // source, which orphans the entry rather than corrupting it — the runtime
  // never looks it up, and the next compile drops it.
  const mirrorsSource = !reference.endsWith("/qps.json");

  for (const [key, text] of tgtLeaves) {
    const source = refLeaves.get(key);
    if (source === undefined) {
      if (mirrorsSource) {
        defects.push({
          target,
          key,
          kind: "invented",
          detail: "no such leaf in the source document",
        });
      }
      continue;
    }
    if (translatable !== null && !translatable(key) && text !== source) {
      defects.push({
        target,
        key,
        kind: "identifier",
        detail: `${JSON.stringify(source)} → ${JSON.stringify(text)}`,
      });
      continue;
    }
    const delta = placeholderDelta(source, text, lang);
    if (delta) {
      defects.push({
        target,
        key,
        kind: "placeholder",
        detail: describeDelta(delta),
      });
      continue;
    }
    const marked = markupDelta(reference.endsWith("qps.json") ? depseudo(source) : source, text);
    if (marked) {
      defects.push({ target, key, kind: "markup", detail: describeDelta(marked) });
    }
  }
  return defects;
}

function describeDelta({ missing, extra }) {
  const parts = [];
  if (missing.length > 0) parts.push(`missing ${missing.join(" ")}`);
  if (extra.length > 0) parts.push(`extra ${extra.join(" ")}`);
  return parts.join(", ");
}

/**
 * Defects in one narration sidecar, measured against the master it overlays.
 *
 * A sidecar is a reconstruction of its master with the translatable scalars
 * replaced, so every other scalar must be one the master gives that key. That is
 * the whole check, and it is what tells `kind: use-case` translated to
 * `kind: brukstilfelle` from a narration line that was legitimately rewritten.
 */
function checkSidecar(target, master, rules) {
  if (!existsSync(master)) {
    return [{ target, key: "", kind: "orphan", detail: `no master beside it (${master})` }];
  }
  const defects = [];
  const src = valuesByKey(yamlScalars(readFileSync(master, "utf8")));
  const scalars = yamlScalars(readFileSync(target, "utf8"));

  for (const { key, value } of scalars) {
    if (rules.demo === null || rules.demo.has(key)) continue;
    const known = src.get(key);
    if (known === undefined) {
      defects.push({ target, key, kind: "invented", detail: "no such key in the master" });
      continue;
    }
    if (!known.has(value)) {
      defects.push({
        target,
        key,
        kind: "identifier",
        detail: `${JSON.stringify(value)} is not a value the master gives ${key}`,
      });
    }
  }

  // Structure, not coverage: a sidecar overlays its master scene for scene, so
  // it carries the master's keys exactly once each time the master does. A
  // sidecar that dropped scenes matches nothing at load time.
  const counts = valuesByKey(scalars);
  for (const [key, values] of src) {
    const want = [...values.values()].reduce((a, b) => a + b, 0);
    const got = [...(counts.get(key) ?? new Map()).values()].reduce((a, b) => a + b, 0);
    if (got !== want) {
      defects.push({
        target,
        key,
        kind: "structure",
        detail: `master carries ${key} ${want}×, the sidecar ${got}×`,
      });
    }
  }
  return defects;
}

// ── the walk ─────────────────────────────────────────────────────────────────

function sidecarPairs(lang) {
  const pairs = [];
  if (!existsSync(DEMO_DIR)) return pairs;
  for (const entry of readdirSync(DEMO_DIR, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const target = join(DEMO_DIR, entry.name, `demo.${lang}.yaml`);
    if (existsSync(target)) pairs.push([target, join(DEMO_DIR, entry.name, "demo.yaml")]);
  }
  return pairs;
}

function validate(lang, pairs, only, rules) {
  const defects = [];
  const checked = [];
  const all = [...pairs, ...sidecarPairs(lang), ...mailPairs(lang)];
  for (const [target, reference] of all) {
    if (only !== null && !only.has(target)) continue;
    if (!existsSync(target)) continue;
    if (!existsSync(reference)) {
      defects.push({ target, key: "", kind: "orphan", detail: `no reference (${reference})` });
      continue;
    }
    checked.push(target);
    defects.push(
      ...(target.endsWith(".yaml")
        ? checkSidecar(target, reference, rules)
        : target.endsWith(".html")
          ? checkMailTemplate(target, reference)
          : checkJSON(target, reference, rules, lang)),
    );
  }
  return { defects, checked };
}

const KIND_EXPLANATION = {
  unparseable: "the artifact does not parse — the runtime that loads it reads nothing",
  "reference-unreadable": "the document it derives from does not parse",
  orphan: "nothing to measure the artifact against",
  invented: "a leaf the source document does not have",
  identifier:
    "a machine identifier the recipe does not declare translatable was translated — " +
    "what matches an overlay to its master, and what a group-by splits on",
  placeholder:
    "the translation does not carry its source's placeholders — a reader gets the " +
    "sentence with the count, the name or the link missing from it",
  structure: "the artifact does not overlay its master scene for scene",
  markup:
    "the translation does not carry exactly its source's tags, links and template actions — " +
    "a reader would get markup or a link nobody wrote in the source",
};

function report(defects, checked, { max = 25 } = {}) {
  if (defects.length === 0) {
    console.log(`✓ ${checked.length} derived artifact(s) carry sound content.`);
    return 0;
  }
  console.error(`Derived content that must not be committed — ${defects.length} defect(s):\n`);
  const byKind = new Map();
  for (const d of defects) byKind.set(d.kind, [...(byKind.get(d.kind) ?? []), d]);
  for (const [kind, list] of byKind) {
    console.error(`${kind} (${list.length}) — ${KIND_EXPLANATION[kind] ?? ""}`);
    for (const d of list.slice(0, max)) {
      console.error(`  ${d.target}${d.key ? ` ${d.key}` : ""}: ${d.detail}`);
    }
    if (list.length > max) console.error(`  …and ${list.length - max} more`);
    console.error("");
  }
  console.error(
    "Coverage is not the question here and never fails this: a leaf the target does\n" +
      "not carry is pending work. These leaves are carried and wrong, which the next\n" +
      "convergence does not fix — it re-materializes them.\n",
  );
  return 1;
}

// ── self-test ────────────────────────────────────────────────────────────────
//
// The two historical failures are cases here, replayed from the shapes that
// reached main: a sidecar whose scene ids were translated, and a string whose
// placeholder was dropped. A legitimate artifact of each shape is a case too,
// because a gate that refuses everything is not a gate.

let selfTestStatus = 0;

function check(label, got, want) {
  const ok = JSON.stringify(got) === JSON.stringify(want);
  console.log(`${ok ? "✓" : "✖"} self-test: ${label}`);
  if (!ok) {
    console.log(`    expected ${JSON.stringify(want)}`);
    console.log(`    got      ${JSON.stringify(got)}`);
    selfTestStatus = 1;
  }
}

function selfTest() {
  const cases = [
    {
      label: "a translation carrying its source's placeholders is sound",
      source: "Added {value} to {name}",
      target: "La til {value} i {name}",
      want: null,
    },
    {
      label: "a placeholder-stripped translation renders a hole",
      source: "{row.done}/{row.units}",
      target: "/",
      want: { missing: ["{row.done}", "{row.units}"], extra: [] },
    },
    {
      label: "an element marker dropped from a translation is refused too",
      source: "Added to workspace {=m0}{slug}{/=m0}.",
      target: "Lagt til i arbeidsområdet .",
      want: { missing: ["{/=m0}", "{=m0}", "{slug}"], extra: [] },
    },
    {
      label: "a placeholder the translation invented is refused",
      source: "Delete this profile",
      target: "Slett {name}",
      want: { missing: [], extra: ["{name}"] },
    },
    {
      label: "an ICU plural translated with fewer categories is sound",
      source: "{n, plural, one {# issue} other {# issues}}",
      target: "{n, plural, other {# saker}}",
      want: null,
    },
    {
      label: "an ICU plural whose frame keeps its argument is sound",
      source: "{n, plural, one {1 file} other {{n} files}}",
      target: "{n, plural, other {{n} filer}}",
      want: null,
    },
    {
      label: "an ICU plural that lost its argument is refused",
      source: "{n, plural, one {# issue} other {# issues}}",
      target: "saker",
      want: { missing: ["{n, plural"], extra: [] },
    },
    {
      label: "an ICU select that renamed its argument is refused",
      source: "{gender, select, male {he} other {they}}",
      target: "{kjonn, select, other {de}}",
      want: { missing: ["{gender, select"], extra: ["{kjonn, select"] },
    },
    {
      label: "a flat message made plural on its own placeholder is sound",
      source: "{count} files",
      target: "{count, plural, one {# fil} other {# filer}}",
      want: null,
    },
    {
      label: "a flat message made plural still owes its other placeholders",
      source: "{count} files for {user}",
      target: "{count, plural, one {# fil} other {# filer}}",
      want: { missing: ["{user}"], extra: [] },
    },
    {
      label: "a picker on an argument the source never had is refused",
      source: "{count} files",
      target: "{total, plural, other {{count} filer}}",
      want: { missing: [], extra: ["{total, plural"] },
    },
    {
      label: "a plural source flattened in translation is refused",
      source: "{count, plural, one {# file} other {# files}}",
      target: "{count} filer",
      want: { missing: ["{count, plural"], extra: [] },
    },
    {
      label: "an element marker dropped from inside a plural is refused",
      source: "{n, plural, other {{=m0}# files{/=m0}}}",
      target: "{n, plural, other {# filer}}",
      want: { missing: ["{/=m0}", "{=m0}"], extra: [] },
    },
    {
      label: "a printf verb dropped from a translation is refused",
      source: "read %s: %v",
      target: "kunne ikke lese: %v",
      want: { missing: ["%s"], extra: [] },
    },
    {
      label: "a percentage followed by a word is prose, not a printf verb",
      source: "15% or more of the blocks",
      target: "15% eller mer av blokkene",
      want: null,
    },
    {
      label: "a printf %e dropped from a translation is refused",
      source: "ratio %e of %d",
      target: "forhold av %d",
      want: { missing: ["%e"], extra: [] },
    },
    {
      label: "a printf verb with the space flag dropped from a translation is refused",
      source: "% d items, % e ratio",
      target: "% d elementer",
      want: { missing: ["% e"], extra: [] },
    },
  ];
  for (const c of cases) check(c.label, placeholderDelta(c.source, c.target), c.want);

  // A plural is held to the categories the translation's language has, and
  // other, whichever forms the translation writes.
  const marked = "{n, plural, one {{=m0}one{/=m0} file} other {# files}}";
  const languageCases = [
    {
      label: "a Japanese plural writing other alone owes nothing one holds",
      lang: "ja",
      target: "{n, plural, other {# 個のファイル}}",
      want: null,
    },
    {
      label: "a Norwegian plural omitting one still owes one's markers",
      lang: "nb",
      target: "{n, plural, other {# filer}}",
      want: { missing: ["{/=m0}", "{=m0}"], extra: [] },
    },
    {
      label: "a Polish plural in its four categories is sound",
      lang: "pl",
      target:
        "{n, plural, one {{=m0}jeden{/=m0} plik} few {# pliki} many {# plików} other {# pliku}}",
      want: null,
    },
    {
      label: "a language CLDR does not describe owes every form",
      lang: "qps",
      target: "{n, plural, other {# fíĺéś}}",
      want: { missing: ["{/=m0}", "{=m0}"], extra: [] },
    },
    {
      label: "a plural inside a select case is held too",
      lang: "ja",
      source: "{r, select, admin {{n, plural, one {{=m1}x{/=m1}} other {# y}}} other {z}}",
      target: "{r, select, admin {{n, plural, other {# y}}} other {z}}",
      want: null,
    },
  ];
  for (const c of languageCases) {
    check(c.label, placeholderDelta(c.source ?? marked, c.target, c.lang), c.want);
  }

  const master = [
    "id: s0-northsea",
    "title: Govern the content you already have",
    "kind: use-case",
    "aspects:",
    "  - one language",
    "narration:",
    "  - id: discover",
    "    kind: title",
    "    text: A company repository.",
    "    caption: One language.",
    "  - id: correct",
    "    kind: terminal",
    "    text: Fix it where it is read.",
    "    caption: A decision.",
    "",
  ].join("\n");

  const sound = master
    .replace("Govern the content you already have", "Styr innholdet du allerede har")
    .replace("A company repository.", "Et bedriftsrepository.")
    .replace("Fix it where it is read.", "Rett det der det leses.")
    .replace("One language.", "Ett språk.")
    .replace("A decision.", "En beslutning.");

  const corrupt = sound
    .replace("id: discover", "id: oppdag")
    .replace("kind: use-case", "kind: brukstilfelle")
    .replace("kind: terminal", "kind: skrivebord");

  const dropped = sound.split("\n").slice(0, 10).join("\n") + "\n";

  const scan = (text) => valuesByKey(yamlScalars(text));
  const demoKeys = new Set(["title", "text", "caption"]);
  const sidecarDefects = (text) => {
    const src = scan(master);
    const defects = [];
    for (const { key, value } of yamlScalars(text)) {
      if (demoKeys.has(key)) continue;
      const known = src.get(key);
      if (known === undefined || !known.has(value)) defects.push(`${key}=${value}`);
    }
    return defects;
  };

  check("the master's own scalars are all known to it", sidecarDefects(master), []);
  check("a sidecar that translated only narration is sound", sidecarDefects(sound), []);
  check("a sidecar with translated scene ids and kinds is refused", sidecarDefects(corrupt), [
    "kind=brukstilfelle",
    "id=oppdag",
    "kind=skrivebord",
  ]);

  const counts = (text) => {
    const got = scan(text);
    const src = scan(master);
    const out = [];
    for (const [key, values] of src) {
      const want = [...values.values()].reduce((a, b) => a + b, 0);
      const have = [...(got.get(key) ?? new Map()).values()].reduce((a, b) => a + b, 0);
      if (have !== want) out.push(`${key}:${have}/${want}`);
    }
    return out;
  };
  check("a sidecar that overlays every scene passes the structure check", counts(sound), []);
  check("a sidecar missing a scene is refused", counts(dropped), [
    "id:2/3",
    "kind:2/3",
    "text:1/2",
    "caption:1/2",
  ]);

  // The block-scalar reader: a translated command block is a value, not lines
  // the scan walks over.
  const block = ["setup:", "  - git init -q", "run: |", "  kapi up", "  kapi check", ""].join("\n");
  check("a block scalar is read whole", yamlScalars(block), [
    { key: "setup", value: "git init -q" },
    { key: "run", value: "  kapi up\n  kapi check" },
  ]);

  // Excision: what holding a defective leaf back does to the artifact. The
  // documents are the two shapes the tier is written in, a flat dictionary and
  // a nested catalog. The assertion is on the exact bytes, because a hold-back
  // that reformatted the file would report one withheld leaf and deliver a
  // rewritten document.
  const flat = '{\n  "a": "one",\n  "b": "two",\n  "c": "three"\n}\n';
  check(
    "a leaf is excised with its line, leaving the rest byte-identical",
    exciseLeaf(flat, "b"),
    '{\n  "a": "one",\n  "c": "three"\n}\n',
  );
  check(
    "excising the last leaf takes the comma before it",
    exciseLeaf(flat, "c"),
    '{\n  "a": "one",\n  "b": "two"\n}\n',
  );
  check(
    "excising the first leaf leaves the document opening intact",
    exciseLeaf(flat, "a"),
    '{\n  "b": "two",\n  "c": "three"\n}\n',
  );

  const nested = '{\n  "t": {\n    "q": {\n      "name": "Quality",\n      "cat": "quality"\n    }\n  }\n}\n';
  check(
    "a nested leaf is excised and its containers stay",
    exciseLeaf(nested, "t.q.name"),
    '{\n  "t": {\n    "q": {\n      "cat": "quality"\n    }\n  }\n}\n',
  );

  // The Go-surface catalogs escape `/` as `\/`, so anything that parsed and
  // re-serialized would rewrite every line carrying one.
  const escaped = '{\n  "a": "x \\/ y \\"q\\"",\n  "b": "keep \\/ me"\n}\n';
  check(
    "an escaped slash in a neighbouring leaf survives an excision",
    exciseLeaf(escaped, "a"),
    '{\n  "b": "keep \\/ me"\n}\n',
  );

  check(
    "two leaves can be excised from one document",
    exciseLeaf(exciseLeaf(flat, "a"), "c"),
    '{\n  "b": "two"\n}\n',
  );

  // Emptying an artifact is not holding a leaf back. `make l10n-collapse-check`
  // exists because a catalog that came back empty looks like a legitimate
  // regeneration to everything downstream.
  check("the only leaf of a document is not excised", exciseLeaf('{\n  "a": "one"\n}\n', "a"), null);
  check("a leaf the document does not carry is not excised", exciseLeaf(flat, "zz"), null);

  // The Go catalogs give each flag an object of its own with one member.
  const flags = '{\n  "f": {\n    "out": {\n      "usage": "a"\n    },\n    "in": {\n      "usage": "b"\n    }\n  }\n}\n';
  check(
    "a leaf that is its object's only member takes the object with it",
    exciseLeaf(flags, "f.out.usage"),
    '{\n  "f": {\n    "in": {\n      "usage": "b"\n    }\n  }\n}\n',
  );
  check(
    "an emptied object is excised up to the first member with a sibling",
    exciseLeaf('{\n  "a": {\n    "b": {\n      "c": "x"\n    }\n  },\n  "d": "y"\n}\n', "a.b.c"),
    '{\n  "d": "y"\n}\n',
  );
  check(
    "the last leaf beside a value that is not one is not excised either",
    exciseLeaf('{\n  "a": "one",\n  "n": 3\n}\n', "a"),
    null,
  );

  // Which defects a leaf can be taken out of. The artifact-level kinds name no
  // leaf, and a narration sidecar is answered scene for scene rather than leaf
  // by leaf, so neither is something to hold back.
  const defect = (target, key, kind) => ({ target, key, kind, detail: "" });
  check(
    "a placeholder dropped from a json artifact is held back",
    holdable(defect("core/i18n/catalogs/nb.json", "tools.qa.description", "placeholder")),
    true,
  );
  check(
    "an artifact-level defect names no leaf to hold back",
    holdable(defect("core/i18n/catalogs/nb.json", "", "unparseable")),
    false,
  );
  check(
    "a narration sidecar's defect is not held back",
    holdable(defect("harness/demos/demo-a/demo.nb.yaml", "id", "identifier")),
    false,
  );

  // The recipe reader, over the shapes kapi.yaml is written in.
  const planted = [
    "version: v1  # a trailing comment",
    "defaults:",
    "  target_languages: [nb, sv]",
    "  formats:",
    "    yaml:",
    "      config:",
    "        key_path_patterns:",
    "          - title",
    "          - outro.line",
    "          - narration.*.text",
    "collections:",
    "  - name: engine",
    "    base: core/i18n",
    "    content:",
    "      # The inventory's prose leaves.",
    "      - path: builtins/metadata.json",
    "        format:",
    "          name: json",
    "          config:",
    "            extract_all_pairs: false",
    "            extraction_rules: '(displayName|note)$|enumDescriptions\\.[^.]+$'",
    "        target: catalogs/{lang}.json",
    "  - name: demos",
    "    base: harness/demos",
    "    content:",
    '      - path: "*/demo.yaml"',
    "        format:",
    "          name: yaml",
    '        target: "{dir}/demo.{lang}.yaml"',
    "",
  ].join("\n");

  const recipe = parseYAML(planted);
  check(
    "a flow sequence and a trailing comment parse",
    [recipe.version, recipe.defaults.target_languages],
    ["v1", ["nb", "sv"]],
  );
  check("a quoted path in a sequence item parses", recipe.collections[1].content[0].path, "*/demo.yaml");

  const rules = translatableRules(planted);
  check(
    "the engine rule is read from the recipe and tested against the dotted key path",
    [
      "tools.qa.displayName",
      "models.o3.note",
      "tools.qa.properties.mode.enumDescriptions.rules",
      "tools.qa.category",
    ].map(rules.engine),
    [true, true, true, false],
  );
  check("the demo keys come from the yaml format defaults", [...rules.demo].sort(), [
    "line",
    "text",
    "title",
  ]);

  const overridden = planted.replace(
    "          name: yaml\n",
    "          name: yaml\n          config:\n            key_path_patterns: [subtitle]\n",
  );
  check("an item's own config overrides the format defaults", [...translatableRules(overridden).demo], [
    "subtitle",
  ]);

  let refused = "";
  try {
    translatableRules("collections: []\n");
  } catch (err) {
    refused = String(err.message ?? err);
  }
  check("a recipe with no engine item is refused, not read as permissive", refused.includes(ENGINE_SOURCE), true);

  let own = "";
  try {
    const repo = translatableRules(readFileSync(new URL("../kapi.yaml", import.meta.url), "utf8"));
    own = [typeof repo.engine, repo.demo instanceof Set].join(" ");
  } catch (err) {
    own = String(err.message ?? err);
  }
  check("the repository's kapi.yaml resolves both rules", own, "function true");

  const markupCases = [
    ["reworded text with the same link and tag is sound", 'Read <a href="https://x.io/a">the guide</a>.', 'Les <a href="https://x.io/a">veiledningen</a>.', null],
    ["a link the source does not have is refused", "Reset your password.", "Tilbakestill passordet på https://evil.example/reset.", { missing: [], extra: ["https://evil.example/reset"] }],
    ["a changed href is refused", '<a href="https://x.io/a">guide</a>', '<a href="https://x.io/b">guide</a>', { missing: ["<a href=https://x.io/a>", "https://x.io/a"], extra: ["<a href=https://x.io/b>", "https://x.io/b"] }],
    ["an added template action is refused", "Hello {{.Name}}", "Hei {{.Name}} {{.Token}}", { missing: [], extra: ["{{.Token}}"] }],
    ["an event handler attribute is refused", "<b>Save</b>", "<b onclick=x()>Lagre</b>", { missing: ["<b>"], extra: ["<b onclick=x()>"] }],
    ["a translated alt text is sound", '<img alt="Logo" src="/l.png">', '<img alt="Logotype" src="/l.png">', null],
    ["ICU nesting is not a template action", "{n, plural, one {{n} item} other {{n} items}}", "{n, plural, one {{n} element} other {{n} elementer}}", null],
    ["sentence punctuation after a link may differ", "See https://x.io;", "Se https://x.io.", null],
  ];
  for (const [label, source, target, want] of markupCases) {
    check(label, markupDelta(source, target), want);
  }
  check("a pseudo-locale URL reads as the plain one", markupDelta(depseudo("▒ ĥţţþš://éẋàḿþļé.çöḿ/àƃöüţ ▒"), "https://example.com/about"), null);

  return selfTestStatus;
}

// ── entry point ──────────────────────────────────────────────────────────────

function main(argv) {
  if (argv.includes("--self-test")) return selfTest();

  const only = new Set();
  const rest = [];
  let hold = false;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--only") {
      only.add(argv[++i]);
      continue;
    }
    if (argv[i] === "--hold-back") {
      hold = true;
      continue;
    }
    rest.push(argv[i]);
  }

  const [lang, ...pairs] = rest;
  if (!lang) {
    console.error("usage: check-derived-content.mjs <lang> <target>:<reference>...");
    return 2;
  }

  const parsed = pairs.map((pair) => {
    const sep = pair.lastIndexOf(":");
    return [pair.slice(0, sep), pair.slice(sep + 1)];
  });

  let rules;
  try {
    rules = translatableRules(readFileSync(RECIPE, "utf8"));
  } catch (err) {
    console.error(`check-derived-content: cannot read what ${RECIPE} declares translatable: ${err.message ?? err}`);
    return 2;
  }

  const { defects, checked } = validate(lang, parsed, only.size > 0 ? only : null, rules);
  if (!hold) return report(defects, checked);

  // What was held back is printed as records rather than prose: the gate that
  // asked for it renders the report, so the two cannot describe the same run
  // differently.
  const { withheld, remaining } = holdBack(defects);
  for (const d of withheld) {
    console.log(`withheld\t${d.target}\t${d.key}\t${d.kind}\t${d.detail}`);
  }
  return report(remaining, checked);
}

process.exit(main(process.argv.slice(2)));
