import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import BrowserOnly from "@docusaurus/BrowserOnly";
import Translate, { translate } from "@docusaurus/Translate";
import useBaseUrl from "@docusaurus/useBaseUrl";
import { usePluginData } from "@docusaurus/useGlobalData";
import clsx from "clsx";
import { FileText, FolderOpen, LockKeyhole } from "lucide-react";
import { ChunkSafeSuspense } from "../ChunkErrorBoundary";
import { lazyWithRetry } from "../../lib/chunkReload";
import type { FrontPageData } from "../home/formatFamilies";
import { createPageEngine } from "./pageEngine";
import { SAMPLE_EXCERPT, SAMPLE_FILE, SAMPLE_WORDS, type ExcerptLine } from "./sample";
import type { Word } from "./words";
import styles from "./open.module.css";

// The front page's main action: open a document and see it on the page, with
// its terms and findings marked. Until a visitor opens one, this module draws a
// panel and fetches nothing. Opening a file loads the reading (the preview kit)
// and the engine (kapi-cli.wasm), which runs in a Worker of this page and in
// memory, so the file is read here, sent nowhere and kept nowhere.

const OpenedFile = lazyWithRetry(() => import("./OpenedFile"));

/** The largest file the page opens. Kapi Desktop opens larger ones. */
const MAX_BYTES = 20_000_000;

export interface FileToOpen {
  /** Changes with every opening, so opening a file again starts over. */
  key: number;
  name: string;
  bytes: Uint8Array;
  words: readonly Word[];
}

function Excerpt({ line }: { line: ExcerptLine }): ReactNode {
  const out: ReactNode[] = [];
  let at = 0;
  for (const mark of line.marks) {
    const from = line.text.indexOf(mark.text, at);
    out.push(
      line.text.slice(at, from),
      <mark key={from} className={styles[mark.as]}>
        {mark.text}
      </mark>,
    );
    at = from + mark.text.length;
  }
  return (
    <>
      {out}
      {line.text.slice(at)}
    </>
  );
}

export default function OpenFile(): ReactNode {
  const [file, setFile] = useState<FileToOpen | null>(null);
  const [over, setOver] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const [fetching, setFetching] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const { engineMegabytes } = usePluginData("neokapi-front-page") as FrontPageData;
  const sampleUrl = useBaseUrl(`/samples/${SAMPLE_FILE}`);
  const [engine] = useState(createPageEngine);
  const opened = useRef(0);
  const closed = useRef(false);

  const open = useCallback((name: string, bytes: Uint8Array, words: readonly Word[]) => {
    opened.current += 1;
    setProblem(null);
    setFile({ key: opened.current, name, bytes, words });
  }, []);

  const openPicked = useCallback(
    async (picked: File | undefined) => {
      if (!picked) return;
      if (picked.size > MAX_BYTES) {
        setProblem(
          translate({
            id: "home.open.tooLarge",
            message: "This page opens files up to 20 MB. Open a larger one in Kapi Desktop.",
          }),
        );
        return;
      }
      try {
        open(picked.name, new Uint8Array(await picked.arrayBuffer()), []);
      } catch {
        setProblem(
          translate({ id: "home.open.unreadable", message: "The browser could not read that." }),
        );
      }
    },
    [open],
  );

  const openSample = useCallback(async () => {
    setFetching(true);
    try {
      const res = await fetch(sampleUrl);
      if (!res.ok) throw new Error(String(res.status));
      open(SAMPLE_FILE, new Uint8Array(await res.arrayBuffer()), SAMPLE_WORDS);
    } catch {
      setProblem(
        translate({ id: "home.open.noSample", message: "The sample could not be loaded." }),
      );
    } finally {
      setFetching(false);
    }
  }, [open, sampleUrl]);

  const pick = useCallback(() => input.current?.click(), []);
  const close = useCallback(() => {
    closed.current = true;
    setFile(null);
  }, []);

  // Leaving the page stops the engine, and with it goes all it held.
  useEffect(() => () => engine.stop(), [engine]);

  // Closing the document puts the focus back on the button that opens one.
  useEffect(() => {
    if (file || !closed.current) return;
    closed.current = false;
    button.current?.focus();
  }, [file]);

  return (
    <div
      className={clsx(styles.panel, over && styles.over)}
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes("Files")) return;
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setOver(false);
        void openPicked(e.dataTransfer.files[0]);
      }}
    >
      <input
        ref={input}
        type="file"
        hidden
        onChange={(e) => {
          void openPicked(e.target.files?.[0]);
          e.target.value = "";
        }}
      />
      {file ? (
        <BrowserOnly>
          {() => (
            <ChunkSafeSuspense
              fallback={
                <p className={styles.status} role="status">
                  <Translate id="home.open.loading">Opening the file…</Translate>
                </p>
              }
            >
              <OpenedFile
                key={file.key}
                file={file}
                engine={engine}
                onOpenAnother={pick}
                onClose={close}
              />
            </ChunkSafeSuspense>
          )}
        </BrowserOnly>
      ) : (
        <div className={styles.idle}>
          <div className={styles.ask}>
            <div className={styles.actions}>
              <button
                ref={button}
                type="button"
                className={clsx("button button--primary button--lg", styles.main)}
                onClick={pick}
              >
                <FolderOpen size={20} aria-hidden="true" />
                <Translate id="home.open.button">Open a file</Translate>
              </button>
              <span className={styles.drop}>
                <Translate id="home.open.drop">or drop one here</Translate>
              </span>
            </div>
            <p className={styles.kinds}>
              <Translate id="home.open.kinds">
                Word, Excel, PowerPoint, PDF, Markdown, HTML, JSON and more.
              </Translate>
            </p>
            <p className={styles.private}>
              <LockKeyhole size={16} aria-hidden="true" />
              <span>
                <Translate id="home.open.private">
                  Your file stays in this browser. The engine downloads once and reads the file on
                  this page.
                </Translate>
                {engineMegabytes !== null && (
                  <>
                    {" "}
                    <Translate id="home.open.size" values={{ size: engineMegabytes }}>
                      {"The download is {size} MB."}
                    </Translate>
                  </>
                )}
              </span>
            </p>
          </div>
          <button
            type="button"
            className={styles.sample}
            onClick={() => void openSample()}
            disabled={fetching}
          >
            <span className={styles.paper} aria-hidden="true">
              <span className={styles.paperTitle}>{SAMPLE_EXCERPT.title}</span>
              {SAMPLE_EXCERPT.lines.map((line) => (
                <span key={line.text} className={styles.paperLine}>
                  <Excerpt line={line} />
                </span>
              ))}
            </span>
            <span className={styles.sampleLabel}>
              <FileText size={16} aria-hidden="true" />
              <Translate id="home.open.sample">Open the sample, a Word document</Translate>
            </span>
          </button>
        </div>
      )}
      {problem && (
        <p className={styles.problem} role="alert">
          {problem}
        </p>
      )}
    </div>
  );
}
