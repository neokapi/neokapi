/**
 * In-context review store + HTTP handler (Node side).
 *
 * Serves review payloads out of a local KBF tree (the output of
 * `neokapi-i18n extract`, translated by kapi) and writes target edits
 * back into the `.kbf.json` files, so a review is a git diff. A project
 * has each language in a folder of its own (`i18n/fr/`) or all of them
 * in the extracted files (translationPlaces).
 *
 * Endpoints (mounted at `/__kapi/review` by the Vite plugin):
 *
 *   GET  {base}/events  → SSE stream of translation updates
 *   GET  {base}/{hash}  → review payload for one block, in every language
 *   PUT  {base}/{hash}  → { locale, text } target write-back
 *
 * The handler is plain Node http — usable behind Vite's connect
 * middleware today and any dev server later.
 */

import { readFileSync, readdirSync, statSync, writeFileSync, existsSync } from "node:fs";
import { join, relative } from "node:path";
import type { IncomingMessage, ServerResponse } from "node:http";

import type { Block, BlockV1, Edition, File as KBFFile, Run } from "@neokapi/kapi-format";
import {
  Kind,
  SchemaVersion,
  flattenRuns,
  isKbfPath,
  marshalFile,
  sourceRuns,
  targetKeys,
  upgradeBlock,
} from "@neokapi/kapi-format";

interface BlockLocation {
  path: string;
  docIndex: number;
  blockIndex: number;
  /** The languages the block has a translation in at this place. */
  locales: Set<string>;
}

export interface ReviewPayload {
  hash: string;
  sourceText: string;
  source: Run[];
  targets: Record<string, { text: string; runs: Run[] }>;
  properties: Block["properties"];
  placeholders: Block["placeholders"];
}

export interface ReviewUpdate {
  hash: string;
  locale: string;
  text: string;
}

/** An edit that has no place in the tree. The message is shown in the panel. */
export class EditRejectedError extends Error {}

export class ReviewStore {
  private readonly kbfDir: string;
  /** Every place a block is in: one for each language file and each repeat. */
  private index = new Map<string, BlockLocation[]>();
  private sourceLocale = "";
  /** Whether a language has files of its own (translationPlaces). */
  private filePerLanguage = false;
  /** mtimeMs per indexed file — index rebuilds when anything drifts. */
  private mtimes = new Map<string, number>();
  private readonly subscribers = new Set<(update: ReviewUpdate) => void>();

  constructor(kbfDir: string) {
    this.kbfDir = kbfDir;
  }

  subscribe(fn: (update: ReviewUpdate) => void): () => void {
    this.subscribers.add(fn);
    return () => this.subscribers.delete(fn);
  }

  private broadcast(update: ReviewUpdate): void {
    for (const fn of this.subscribers) fn(update);
  }

  /** Rebuild the hash index when any .kbf.json file changed. */
  private refresh(): void {
    if (!existsSync(this.kbfDir)) {
      this.index.clear();
      this.mtimes.clear();
      return;
    }
    const files: string[] = [];
    walkFiles(this.kbfDir, files);
    let dirty = files.length !== this.mtimes.size;
    if (!dirty) {
      for (const f of files) {
        const m = statSync(f).mtimeMs;
        if (this.mtimes.get(f) !== m) {
          dirty = true;
          break;
        }
      }
    }
    if (!dirty) return;

    this.index.clear();
    this.filePerLanguage = false;
    this.mtimes.clear();
    for (const path of files) {
      this.mtimes.set(path, statSync(path).mtimeMs);
      this.indexKBF(path);
    }
  }

  private indexKBF(path: string): void {
    try {
      const file = readKBF(path);
      this.sourceLocale = file.project?.sourceLocale ?? this.sourceLocale;
      (file.documents ?? []).forEach((doc, docIndex) => {
        (doc.blocks ?? []).forEach((block, blockIndex) => {
          const locales = new Set(targetKeys(block));
          for (const locale of locales) {
            this.filePerLanguage ||= this.isFileOf(path, locale);
          }
          if (!block.hash) return;
          const places = this.index.get(block.hash) ?? [];
          places.push({ path, docIndex, blockIndex, locales });
          this.index.set(block.hash, places);
        });
      });
    } catch {
      // Unparseable file — skip; extract will rewrite it.
    }
  }

  /**
   * Whether a file is the file of one language, by its path: `i18n/fr/App.kbf.json`,
   * `i18n/App.fr.kbf.json`, `i18n/fr.kbf.json`, or any file when the tree itself is
   * `i18n/fr`. A folder further down belongs to the component (`i18n/src/id/`).
   */
  private isFileOf(path: string, locale: string): boolean {
    const [first, ...rest] = relative(this.kbfDir, path).split(/[\\/]/);
    const words = [
      ...relative(process.cwd(), this.kbfDir).split(/[\\/]/),
      ...first.split("."),
      ...(rest.at(-1) ?? first).split(".").slice(1),
    ];
    return words.map(localeWord).includes(localeWord(locale));
  }

  /**
   * The places a translation into `locale` is written to: the files of the
   * language, and any other file that has this translation of the block. Each
   * of them gets the edit, because `compile` takes the last one it reads. A
   * tree in which no language has files of its own holds every language in the
   * extracted files, and the edit goes there.
   *
   * Empty when only the other languages have a file: kapi would not read the
   * translation from the source's file, nor from another language's.
   */
  private translationPlaces(places: BlockLocation[], locale: string): BlockLocation[] {
    if (!this.filePerLanguage) return places;
    return places.filter((at) => at.locales.has(locale) || this.isFileOf(at.path, locale));
  }

  get(hash: string): ReviewPayload | null {
    this.refresh();
    const files = new Map<string, KBFFile>();
    const blocks = (this.index.get(hash) ?? []).flatMap((at) => {
      const file = files.get(at.path) ?? readKBF(at.path);
      files.set(at.path, file);
      const block = file.documents?.[at.docIndex]?.blocks?.[at.blockIndex];
      return block ? [block] : [];
    });
    const first = blocks[0];
    if (!first) return null;
    // The last translation counts, as it does in `compile`.
    const targets: ReviewPayload["targets"] = {};
    for (const block of blocks) {
      for (const key of targetKeys(block)) {
        const runs = block.editions[key]?.runs ?? [];
        if (runs.length > 0 || !targets[key]) targets[key] = { text: flattenRuns(runs), runs };
      }
    }
    const source = sourceRuns(first);
    return {
      hash,
      sourceText: flattenRuns(source),
      source,
      targets,
      properties: first.properties,
      placeholders: first.placeholders,
    };
  }

  /**
   * Write a target edit back into the `.kbf.json` file of its language
   * (translationPlaces). The edited text is stored as a single text run, the
   * same shape a translator editing the file by hand produces; kapi's
   * validators and content memory treat it as any other unstructured target.
   * The edition records the edit as a person's (reviewedEdition).
   */
  put(hash: string, locale: string, text: string): ReviewPayload | null {
    this.refresh();
    const places = this.index.get(hash);
    if (!places) return null;
    if (localeWord(locale) === localeWord(this.sourceLocale)) {
      throw new EditRejectedError(
        `"${locale}" is the language of the source. Change the text in the component.`,
      );
    }
    const into = this.translationPlaces(places, locale);
    if (into.length === 0) {
      throw new EditRejectedError(
        `${this.kbfDir} has no "${locale}" file with this block. Run \`kapi up\` first.`,
      );
    }
    for (const path of new Set(into.map((at) => at.path))) {
      const file = readKBF(path);
      for (const at of into) {
        if (at.path !== path) continue;
        const block = file.documents?.[at.docIndex]?.blocks?.[at.blockIndex];
        if (!block) continue;
        block.editions = {
          ...block.editions,
          [locale]: reviewedEdition(block.editions[locale], text),
        };
      }
      this.write(path, file);
    }
    this.broadcast({ hash, locale, text });
    return this.get(hash);
  }

  private write(path: string, file: KBFFile): void {
    // Written back under the current root kind and schema, the way kapi's own
    // writer stamps a catalog it rewrites. A catalog an older release of this
    // package or of kapi wrote becomes a current one the first time a target is
    // saved into it. A minor of the current schema keeps its version.
    file.kind = Kind;
    if (file.schemaVersion?.split(".")[0] !== SchemaVersion.split(".")[0]) {
      file.schemaVersion = SchemaVersion;
    }
    let serialized: Uint8Array | string;
    try {
      serialized = marshalFile(file);
    } catch {
      // Hand-made or partial KBF (missing generator/project envelope)
      // — keep it valid JSON rather than refusing the edit.
      serialized = JSON.stringify(file, null, 2) + "\n";
    }
    writeFileSync(path, serialized);
  }
}

/**
 * The edition a reviewer's edit leaves: the edited text as one run, with what
 * the engine records when a person changes a translation (Go
 * `core/change.Consequences`). It is translated, with a human origin stamped
 * now, and keeps the producer's score. The producer's origin, status and
 * derivation described the wording the reviewer replaced, so none of them is
 * kept.
 */
export function reviewedEdition(previous: Edition | undefined, text: string): Edition {
  const edition: Edition = {
    runs: [{ text }] as Run[],
    status: "translated",
    origin: { kind: "human", timestamp: new Date().toISOString().replace(/\.\d+Z$/, "Z") },
  };
  if (previous?.score) edition.score = previous.score;
  return edition;
}

/**
 * Read a catalog for review, in either schema. A hand-made catalog may lack the
 * envelope a strict read wants (kind, version), and review still serves and
 * edits its blocks, so this reads the blocks leniently: each in the shape it was
 * written, upgraded to editions (upgradeBlock).
 */
function readKBF(path: string): KBFFile {
  const file = JSON.parse(readFileSync(path, "utf-8")) as KBFFile;
  for (const doc of file.documents ?? []) {
    doc.blocks = (doc.blocks ?? []).map((block) => upgradeBlock(block as Block | BlockV1));
  }
  return file;
}

function walkFiles(dir: string, out: string[]): void {
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) =>
    Buffer.compare(Buffer.from(a.name), Buffer.from(b.name)),
  );
  for (const entry of entries) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) walkFiles(path, out);
    else if (entry.isFile() && isKbfPath(path)) out.push(path);
  }
}

/** A language's name as it is compared in a path: `pt-BR` and `pt_br` are one. */
function localeWord(locale: string): string {
  return locale.toLowerCase().replaceAll("_", "-");
}

// ─── HTTP handler ────────────────────────────────────────────

/**
 * Handle one request under the review base path. `url` is the path
 * AFTER the base (leading slash, no query). Returns false when the
 * route doesn't match (caller falls through to the next middleware).
 */
export function handleReviewRequest(
  store: ReviewStore,
  req: IncomingMessage,
  res: ServerResponse,
  url: string,
): boolean {
  const [path] = url.split("?");
  const seg = path.replace(/^\/+/, "");

  if (req.method === "GET" && seg === "events") {
    res.writeHead(200, {
      "content-type": "text/event-stream",
      "cache-control": "no-cache",
      connection: "keep-alive",
    });
    res.write(":ok\n\n");
    const unsubscribe = store.subscribe((update) => {
      res.write(`data: ${JSON.stringify(update)}\n\n`);
    });
    req.on("close", unsubscribe);
    return true;
  }

  if (seg.length > 0 && !seg.includes("/")) {
    if (req.method === "GET") {
      const payload = store.get(seg);
      if (!payload) {
        json(res, 404, { error: `no block with hash ${seg}` });
        return true;
      }
      json(res, 200, payload);
      return true;
    }
    if (req.method === "PUT") {
      readBody(req)
        .then((body) => {
          const { locale, text } = JSON.parse(body) as { locale?: string; text?: string };
          if (!locale || typeof text !== "string") {
            json(res, 400, { error: "body must be { locale, text }" });
            return;
          }
          const updated = store.put(seg, locale, text);
          if (!updated) {
            json(res, 404, { error: `no block with hash ${seg}` });
            return;
          }
          json(res, 200, updated);
        })
        .catch((e) =>
          e instanceof EditRejectedError
            ? json(res, 409, { error: e.message })
            : json(res, 400, { error: String(e) }),
        );
      return true;
    }
  }

  return false;
}

function json(res: ServerResponse, status: number, body: unknown): void {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
}

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    req.on("data", (c: Buffer) => chunks.push(c));
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    req.on("error", reject);
  });
}
