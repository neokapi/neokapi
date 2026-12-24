import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import Link from "@docusaurus/Link";
import Translate, { translate } from "@docusaurus/Translate";
import { Plus, X } from "lucide-react";
import { FormatPreview, type ContentTree } from "@neokapi/ui-primitives/preview";
import type { KapiRuntime } from "@neokapi/kapi-playground/runtime";
import { useKapiPlaygroundConfig } from "../KapiPlayground/config";
import type { FileToOpen } from "./OpenFile";
import { collectMarks, type Mark } from "./marks";
import type { PageEngine } from "./pageEngine";
import { addWord, parseWord, type Word } from "./words";
import styles from "./open.module.css";

// An opened file: the document as its reader sees it, with its terms and its
// findings marked, and both listed beside it. The engine marks them, over the
// starter pack below and the words in the list, and a word added to the list
// marks the document again.

/** The starter pack a document is held to, beside the words in the list. */
const PACK = "technical-docs";

/** Where the engine finds the file, in its own memory, for the length of one read. */
const DIR = "/tmp/open";

async function readFile(
  rt: KapiRuntime,
  file: FileToOpen,
  words: readonly Word[],
): Promise<ContentTree> {
  const path = `${DIR}/${file.name.replace(/[/\\]/g, "_")}`;
  rt.vol.mkdirp(DIR);
  rt.vol.writeFile(path, file.bytes);
  try {
    const read = await rt.inspectAnnotated(path, {
      term: false,
      brand: true,
      qa: true,
      pack: PACK,
      words: words.map((w) => ({ use: w.use, avoid: w.avoid })),
    });
    if (!read.ok || !read.tree) throw new Error(read.error ?? "");
    return read.tree as unknown as ContentTree;
  } finally {
    rt.vol.remove(path);
  }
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
  const [tree, setTree] = useState<ContentTree | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<string | undefined>();
  const heading = useRef<HTMLHeadingElement>(null);
  const page = useRef<HTMLDivElement>(null);

  // Each reading waits for the one before it, and only the latest is shown.
  const reading = useRef<Promise<unknown>>(Promise.resolve());
  useEffect(() => {
    let current = true;
    const read = async () => (current ? readFile(await engine.runtime(assets), file, words) : null);
    const next = reading.current.then(read, read);
    reading.current = next;
    next.then(
      (read) => {
        if (current && read) setTree(read);
      },
      (e: unknown) => {
        if (current) setError(e instanceof Error ? e.message : String(e));
      },
    );
    return () => {
      current = false;
    };
  }, [assets, engine, file, words]);

  useEffect(() => heading.current?.focus(), []);

  const marks = useMemo(() => (tree ? collectMarks(tree) : null), [tree]);

  const show = useCallback((mark: Mark) => {
    setSelected(mark.block);
    const block = page.current?.querySelector(`[data-block-id="${CSS.escape(mark.block)}"]`);
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    block?.scrollIntoView({ block: "center", behavior: still ? "auto" : "smooth" });
  }, []);

  return (
    <section className={styles.opened} aria-labelledby="opened-file">
      <header className={styles.bar}>
        <h2 id="opened-file" ref={heading} tabIndex={-1} className={styles.name}>
          {file.name}
        </h2>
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
      ) : !tree || !marks ? (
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
            <FormatPreview tree={tree} selectedBlockId={selected} />
          </div>
          <aside className={styles.side}>
            <p className={styles.srOnly} role="status">
              {translate(
                {
                  id: "home.open.summary",
                  message: "The document is open. Terms: {terms}. Findings: {findings}.",
                },
                { terms: marks.terms.size, findings: marks.findings.length },
              )}
            </p>
            <Findings findings={marks.findings} onShow={show} />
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
  onShow,
}: {
  findings: Mark[];
  onShow: (mark: Mark) => void;
}): ReactNode {
  return (
    <section>
      <h3 className={styles.listTitle}>
        <Translate id="home.open.findings">Findings</Translate>{" "}
        <span className={styles.count}>{findings.length}</span>
      </h3>
      {findings.length === 0 ? (
        <p className={styles.none}>
          <Translate id="home.open.noFindings">Nothing to report.</Translate>
        </p>
      ) : (
        <ul className={styles.list}>
          {findings.map((finding, i) => (
            <li key={i}>
              <button type="button" className={styles.row} onClick={() => onShow(finding)}>
                {finding.text.trim() !== "" && (
                  <mark className={findingClass(finding)}>{finding.text}</mark>
                )}
                <span>{advice(finding)}</span>
              </button>
            </li>
          ))}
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
