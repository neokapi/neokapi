import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import Link from "@docusaurus/Link";
import Translate, { translate } from "@docusaurus/Translate";
import { Download, Plus, X } from "lucide-react";
import {
  FormatPreview,
  LoadPictureContext,
  type ContentTree,
  type ShownPictures,
} from "@neokapi/ui-primitives/preview";
import type { DocumentPictures, KapiRuntime } from "@neokapi/kapi-playground/runtime";
import { useKapiPlaygroundConfig } from "../KapiPlayground/config";
import type { FileToOpen } from "./OpenFile";
import { applyFix, fixText, possibleFixes } from "./fixes";
import { collectMarks, type Mark } from "./marks";
import type { PageEngine } from "./pageEngine";
import { filePictures } from "./pictures";
import { addWord, parseWord, type Word } from "./words";
import styles from "./open.module.css";

// An opened file: the document as its reader sees it, with its terms and its
// findings marked, and both listed beside it. The engine marks them, over the
// starter pack below and the words in the list, and a word added to the list
// marks the document again. A finding the engine can fix offers its fix, which
// the engine writes into the file, and the visitor can download the result.

/** The starter pack a document is held to, beside the words in the list. */
const PACK = "technical-docs";

/** Where the engine finds the file, in its own memory, while it works on it. */
const DIR = "/tmp/open";

/** The file as it is now, and the fix that made it so. */
interface Version {
  bytes: Uint8Array;
  change?: { from: string; to: string };
}

/** Give the engine the file for the length of `use`. */
async function withFile<T>(
  rt: KapiRuntime,
  name: string,
  bytes: Uint8Array,
  use: (path: string) => Promise<T>,
): Promise<T> {
  const path = `${DIR}/${name.replace(/[/\\]/g, "_")}`;
  rt.vol.mkdirp(DIR);
  // The engine edits the files under its working directory.
  rt.chdir(DIR);
  rt.vol.writeFile(path, bytes);
  try {
    return await use(path);
  } finally {
    rt.vol.remove(path);
  }
}

async function readTree(
  rt: KapiRuntime,
  path: string,
  words: readonly Word[],
): Promise<{ tree: ContentTree; writable: boolean; pictures: DocumentPictures }> {
  const read = await rt.inspectAnnotated(path, {
    term: false,
    brand: true,
    qa: true,
    pack: PACK,
    words: words.map((w) => ({ use: w.use, avoid: w.avoid })),
    fix: true,
    pictures: true,
  });
  if (!read.ok || !read.tree) throw new Error(read.error ?? "");
  return {
    tree: read.tree as unknown as ContentTree,
    writable: !!read.writable,
    pictures: read.pictures ?? {},
  };
}

function download(name: string, bytes: Uint8Array) {
  const url = URL.createObjectURL(new Blob([bytes as BlobPart]));
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  // The browser reads the address after the click returns.
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

/** The colour the document gives a finding: a word rule's, or any other rule's. */
const findingClass = ({ props }: Mark) =>
  props.category === "voice-vocabulary" ? styles.word : styles.style;

/** What to do about a finding, in a few words. */
function advice({ props }: Mark): string {
  if (props.replacement) {
    return translate({ id: "home.open.use", message: "Use “{word}”" }, { word: props.replacement });
  }
  if (props.category === "voice-vocabulary") {
    return translate({ id: "home.open.avoid", message: "Avoid this word" });
  }
  return props.message ?? "";
}

function Loading({ engine }: { engine: PageEngine }): ReactNode {
  const { loaded, total } =
    useSyncExternalStore(engine.subscribe, engine.progress, engine.progress) ?? {};
  const downloading = !!loaded && loaded !== total;
  return (
    <div className={styles.status} role="status">
      <p>
        {downloading ? (
          <Translate id="home.open.engine">Downloading the engine…</Translate>
        ) : (
          <Translate id="home.open.reading">Reading the file…</Translate>
        )}
      </p>
      {downloading && total ? <progress max={total} value={loaded} /> : <progress />}
    </div>
  );
}

export default function OpenedFile({
  file,
  engine,
  onOpenAnother,
  onClose,
}: {
  file: FileToOpen;
  engine: PageEngine;
  onOpenAnother: () => void;
  onClose: () => void;
}): ReactNode {
  const assets = useKapiPlaygroundConfig();
  const [words, setWords] = useState<Word[]>(() => [...file.words]);
  const [version, setVersion] = useState<Version>({ bytes: file.bytes });
  const [shown, setShown] = useState<{
    tree: ContentTree;
    /** Whether kapi can change the file and keep the rest of it as it is. */
    writable: boolean;
    pictures: DocumentPictures;
    version: Version;
  } | null>(null);
  // A fix names the text it was made for, so one the file could take before
  // stays good until that text changes.
  const [possible, setPossible] = useState<ReadonlySet<string>>(() => new Set());
  const [error, setError] = useState<string | null>(null);
  // While a fix is written, no other one is taken.
  const [fixing, setFixing] = useState(false);
  const [refused, setRefused] = useState(false);
  const [selected, setSelected] = useState<string | undefined>();
  const heading = useRef<HTMLHeadingElement>(null);
  const page = useRef<HTMLDivElement>(null);

  // The engine does one thing with the file at a time, and only the latest
  // reading is shown.
  const working = useRef<Promise<unknown>>(Promise.resolve());
  const inTurn = useCallback(<T,>(work: () => Promise<T>): Promise<T> => {
    const next = working.current.then(work, work);
    working.current = next;
    return next;
  }, []);
  useEffect(() => {
    let current = true;
    inTurn(async () => {
      if (!current) return;
      const rt = await engine.runtime(assets);
      await withFile(rt, file.name, version.bytes, async (path) => {
        const read = await readTree(rt, path, words);
        if (!current) return;
        const next = { ...read, version };
        // The document shows before its fixes are tried on this copy. After a
        // fix it is on the page already, and changes together with them.
        if (!version.change) setShown(next);
        const offered = collectMarks(read.tree).findings.flatMap((f) => f.props.fix ?? []);
        // A trial that fails leaves the document on the page, with no fixes.
        const can = await possibleFixes(rt, path, offered).catch(() => new Set<string>());
        if (!current) return;
        setShown(next);
        setPossible(can);
      });
    }).then(
      () => {
        if (current) setFixing(false);
      },
      (e: unknown) => {
        if (current) setError(e instanceof Error ? e.message : String(e));
      },
    );
    return () => {
      current = false;
    };
  }, [assets, engine, file, inTurn, version, words]);

  // A fix changes words and no picture, so they are read from the file as it came.
  const [pictures] = useState(() =>
    filePictures((use) =>
      inTurn(async () => {
        const rt = await engine.runtime(assets);
        return withFile(rt, file.name, file.bytes, (path) => use((id) => rt.picture(path, id)));
      }),
    ),
  );
  useEffect(() => pictures.close, [pictures]);
  const shownPictures = useMemo<ShownPictures | undefined>(
    () => (shown ? { doc: file.name, at: shown.pictures } : undefined),
    [shown, file.name],
  );

  useEffect(() => heading.current?.focus(), []);

  const marks = useMemo(() => (shown ? collectMarks(shown.tree) : null), [shown]);

  const show = useCallback((mark: Mark) => {
    setSelected(mark.block);
    const block = page.current?.querySelector(`[data-block-id="${CSS.escape(mark.block)}"]`);
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    block?.scrollIntoView({ block: "center", behavior: still ? "auto" : "smooth" });
  }, []);

  const accept = (finding: Mark, fix: string) => {
    setFixing(true);
    setRefused(false);
    show(finding);
    inTurn(async () => {
      const rt = await engine.runtime(assets);
      return withFile(rt, file.name, version.bytes, async (path) => {
        await applyFix(rt, fix);
        return rt.vol.readFile(path);
      });
    }).then(
      (bytes) => setVersion({ bytes, change: { from: finding.text, to: fixText(fix) } }),
      () => {
        // The file is as it was. Its other fixes stay.
        setRefused(true);
        setPossible((all) => new Set([...all].filter((f) => f !== fix)));
        setFixing(false);
      },
    );
  };

  return (
    <section className={styles.opened} aria-labelledby="opened-file">
      <header className={styles.bar}>
        <h2 id="opened-file" ref={heading} tabIndex={-1} className={styles.name}>
          {file.name}
        </h2>
        {version.change && (
          <button
            type="button"
            className={`button button--sm button--primary ${styles.withIcon}`}
            onClick={() => download(file.name, version.bytes)}
            disabled={fixing}
          >
            <Download size={14} aria-hidden="true" />
            <Translate id="home.open.download">Download</Translate>
          </button>
        )}
        <button
          type="button"
          className="button button--sm button--secondary"
          onClick={onOpenAnother}
        >
          <Translate id="home.open.another">Open another file</Translate>
        </button>
        <button
          type="button"
          className={styles.icon}
          onClick={onClose}
          aria-label={translate({ id: "home.open.close", message: "Close the file" })}
        >
          <X size={18} aria-hidden="true" />
        </button>
      </header>
      {error !== null ? (
        <div className={styles.status} role="alert">
          <p>
            <Translate id="home.open.failed">kapi could not read this file.</Translate>
          </p>
          {error && <p className={styles.reason}>{error}</p>}
          <Link to="/formats">
            <Translate id="home.open.formats">See the formats it reads</Translate>
          </Link>
        </div>
      ) : !shown || !marks ? (
        <Loading engine={engine} />
      ) : (
        <div className={styles.body}>
          <div
            ref={page}
            className={`kapi-reference ${styles.document}`}
            role="region"
            aria-label={translate({ id: "home.open.document", message: "The document" })}
            tabIndex={0}
          >
            <LoadPictureContext.Provider value={pictures.load}>
              <FormatPreview
                tree={shown.tree}
                pictures={shownPictures}
                selectedBlockId={selected}
              />
            </LoadPictureContext.Provider>
          </div>
          <aside className={styles.side}>
            <p className={styles.srOnly} role="status">
              {shown.version.change
                ? translate(
                    {
                      id: "home.open.changed",
                      message: "Changed “{from}” to “{to}”. Findings: {findings}.",
                    },
                    { ...shown.version.change, findings: marks.findings.length },
                  )
                : translate(
                    {
                      id: "home.open.summary",
                      message: "The document is open. Terms: {terms}. Findings: {findings}.",
                    },
                    { terms: marks.terms.size, findings: marks.findings.length },
                  )}
            </p>
            <Findings
              findings={marks.findings}
              possible={possible}
              writable={shown.writable}
              busy={fixing}
              refused={refused}
              onShow={show}
              onAccept={accept}
            />
            <Terms
              words={words}
              uses={marks.terms}
              onShow={show}
              onAdd={(word) => setWords((all) => addWord(all, word))}
              onRemove={(word) => setWords((all) => all.filter((w) => w !== word))}
            />
          </aside>
        </div>
      )}
    </section>
  );
}

function Findings({
  findings,
  possible,
  writable,
  busy,
  refused,
  onShow,
  onAccept,
}: {
  findings: Mark[];
  /** The fixes the file can take. */
  possible: ReadonlySet<string>;
  /** Whether the file can take any. */
  writable: boolean;
  busy: boolean;
  /** Whether the engine refused the last fix that was pressed. */
  refused: boolean;
  onShow: (mark: Mark) => void;
  onAccept: (mark: Mark, fix: string) => void;
}): ReactNode {
  // A fixed finding leaves the list with the button that was pressed, so the
  // focus goes to the finding that takes its place, or to the list's title.
  const next = useRef<number | null>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const id = useId();
  useEffect(() => {
    if (busy || next.current === null) return;
    const rows = list.current?.children;
    const row = rows?.[Math.min(next.current, rows.length - 1)];
    next.current = null;
    (row?.querySelector("button") ?? title.current)?.focus();
  }, [busy]);
  return (
    <section>
      <h3 className={styles.listTitle} ref={title} tabIndex={-1}>
        <Translate id="home.open.findings">Findings</Translate>{" "}
        <span className={styles.count}>{findings.length}</span>
      </h3>
      {refused && (
        <p role="alert">
          <Translate id="home.open.refused">
            kapi could not make this change. The file is as it was.
          </Translate>
        </p>
      )}
      {!writable && findings.some((f) => f.props.replacement) && (
        <p className={styles.none}>
          <Translate id="home.open.readOnly">
            kapi can show this file here, but cannot change it.
          </Translate>
        </p>
      )}
      {findings.length === 0 ? (
        <p className={styles.none}>
          <Translate id="home.open.noFindings">Nothing to report.</Translate>
        </p>
      ) : (
        <ul className={styles.list} ref={list}>
          {findings.map((finding, i) => {
            const fix = possible.has(finding.props.fix ?? "") ? finding.props.fix : undefined;
            return (
              <li key={i} className={styles.findingRow}>
                <button
                  id={`${id}-${i}`}
                  type="button"
                  className={styles.row}
                  onClick={() => onShow(finding)}
                >
                  {finding.text.trim() !== "" && (
                    <mark className={findingClass(finding)}>{finding.text}</mark>
                  )}
                  {!fix && <span>{advice(finding)}</span>}
                </button>
                {fix && (
                  <button
                    type="button"
                    className={`button button--sm button--secondary ${styles.fix}`}
                    disabled={busy}
                    aria-describedby={`${id}-${i}`}
                    onClick={() => {
                      next.current = i;
                      onAccept(finding, fix);
                    }}
                  >
                    {translate(
                      { id: "home.open.use", message: "Use “{word}”" },
                      { word: fixText(fix) },
                    )}
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

function Terms({
  words,
  uses,
  onShow,
  onAdd,
  onRemove,
}: {
  words: readonly Word[];
  uses: ReadonlyMap<string, Mark[]>;
  onShow: (mark: Mark) => void;
  onAdd: (word: Word) => void;
  onRemove: (word: Word) => void;
}): ReactNode {
  const [use, setUse] = useState("");
  const [avoid, setAvoid] = useState("");
  // Each press goes to the next use of the term.
  const at = useRef(new Map<string, number>());
  const first = useRef<HTMLInputElement>(null);
  const word = parseWord(use, avoid);
  return (
    <section>
      <h3 className={styles.listTitle}>
        <Translate id="home.open.terms">Terms</Translate>{" "}
        <span className={styles.count}>{words.length}</span>
      </h3>
      {words.length > 0 && (
        <ul className={styles.list}>
          {words.map((w) => {
            const name = w.use[0];
            const found = uses.get(name) ?? [];
            return (
              <li key={name} className={styles.termRow}>
                <button
                  type="button"
                  className={styles.row}
                  disabled={found.length === 0}
                  onClick={() => {
                    const i = (at.current.get(name) ?? 0) % found.length;
                    at.current.set(name, i + 1);
                    onShow(found[i]);
                  }}
                >
                  <mark className={styles.term}>{name}</mark>
                  <span>
                    {translate({ id: "home.open.uses", message: "Uses: {n}" }, { n: found.length })}
                    {w.avoid.length > 0 && (
                      <>
                        {" · "}
                        {translate(
                          { id: "home.open.not", message: "not “{word}”" },
                          { word: w.avoid[0] },
                        )}
                      </>
                    )}
                  </span>
                </button>
                <button
                  type="button"
                  className={styles.icon}
                  onClick={() => onRemove(w)}
                  aria-label={translate(
                    { id: "home.open.remove", message: "Remove {word}" },
                    { word: name },
                  )}
                >
                  <X size={14} aria-hidden="true" />
                </button>
              </li>
            );
          })}
        </ul>
      )}
      <form
        className={styles.add}
        onSubmit={(e) => {
          e.preventDefault();
          if (!word) return;
          onAdd(word);
          setUse("");
          setAvoid("");
          first.current?.focus();
        }}
      >
        <label>
          <Translate id="home.open.say">Say</Translate>
          <input
            ref={first}
            value={use}
            onChange={(e) => setUse(e.target.value)}
            placeholder={translate({ id: "home.open.sayHint", message: "customer, customers" })}
            autoComplete="off"
          />
        </label>
        <label>
          <Translate id="home.open.dontSay">not</Translate>
          <input
            value={avoid}
            onChange={(e) => setAvoid(e.target.value)}
            placeholder={translate({ id: "home.open.dontSayHint", message: "client, clients" })}
            autoComplete="off"
          />
        </label>
        <button type="submit" className="button button--sm button--secondary" disabled={!word}>
          <Plus size={14} aria-hidden="true" />
          <Translate id="home.open.add">Add a term</Translate>
        </button>
      </form>
    </section>
  );
}
