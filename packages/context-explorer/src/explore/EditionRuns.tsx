// One edition of a block drawn from its runs (Apache-2.0): placeholders as
// chips named for what they stand for, a paired code's content as marked text,
// a plural or select with each form labelled, and, for a block the server
// marks as Markdown, the Markdown as the document reads (markdownBlocks in
// @neokapi/kapi-format). The runs are projected through a declared RunSpec,
// so no kind of run can drop out of the reading.
import {
  CODE_KIND_WORDS,
  codeDisplays,
  markdownBlocks,
  projectRuns,
  type CodeDisplay,
  type MarkdownInline,
  type ModelRunSpec,
  type Run,
} from "@neokapi/kapi-format";
import { Fragment, type ReactNode } from "react";

/** A code as a chip: its name, or the word for its kind. */
function Chip({ display }: { display: CodeDisplay }) {
  return (
    <span
      className="mx-0.5 inline-flex items-center rounded border border-border bg-muted px-1 align-baseline font-mono text-[0.8em] text-muted-foreground"
      data-testid="run-chip"
      translate="no"
    >
      {display.name ?? CODE_KIND_WORDS[display.kind]}
    </span>
  );
}

const IN_PAIR = "underline decoration-dotted decoration-muted-foreground/60 underline-offset-2";

/** The nodes of a run sequence, read as plain runs. */
function runNodes(runs: readonly Run[], prefix: string): ReactNode[] {
  const code = codeDisplays(runs);
  let i = 0;
  let depth = 0;
  const key = () => `${prefix}-${i++}`;
  const forms = (k: string, branches: Record<string, Run[] | undefined>) =>
    Object.entries(branches).map(([form, rs]) => (
      <span key={`${k}-${form}`} className="block">
        <span className="text-[11px] text-muted-foreground">{form}: </span>
        {runNodes(rs ?? [], `${k}-${form}`)}
      </span>
    ));
  const spec: ModelRunSpec<ReactNode> = {
    text: (r) => (
      <span key={key()} className={depth > 0 ? IN_PAIR : undefined}>
        {r.text}
      </span>
    ),
    ph: ({ ph }) => {
      const display = code.ph(ph);
      if (display.page === undefined) {
        return display.kind === "break" ? (
          <br key={key()} />
        ) : (
          <Chip key={key()} display={display} />
        );
      }
      return (
        <span key={key()} className={depth > 0 ? IN_PAIR : undefined}>
          {display.page}
        </span>
      );
    },
    pcOpen: () => {
      depth++;
      return null;
    },
    pcClose: () => {
      depth = Math.max(0, depth - 1);
      return null;
    },
    sub: ({ sub }) => <Chip key={key()} display={code.sub(sub)} />,
    plural: ({ plural }) => {
      const k = key();
      return (
        <Fragment key={k}>
          <Chip display={code.choice(plural.pivot)} />
          {forms(k, plural.forms)}
        </Fragment>
      );
    },
    select: ({ select }) => {
      const k = key();
      return (
        <Fragment key={k}>
          <Chip display={code.choice(select.pivot)} />
          {forms(k, select.cases)}
        </Fragment>
      );
    },
    fallback: () => <Chip key={key()} display={code.unknown()} />,
  };
  return projectRuns(runs, spec);
}

function safeHref(href: string): string | undefined {
  return /^https?:\/\//i.test(href) ? href : undefined;
}

function inlineNodes(
  nodes: readonly MarkdownInline[],
  key: string,
  pair: { depth: number },
): ReactNode[] {
  return nodes.map((node, i) => {
    const k = `${key}-${i}`;
    switch (node.t) {
      case "text":
        return (
          <span key={k} className={pair.depth > 0 ? IN_PAIR : undefined}>
            {node.text}
          </span>
        );
      case "code":
        return (
          <code key={k} className="rounded bg-muted px-1 py-0.5 font-mono text-[0.85em]">
            {inlineNodes(node.children, k, pair)}
          </code>
        );
      case "strong":
        return <strong key={k}>{inlineNodes(node.children, k, pair)}</strong>;
      case "em":
        return <em key={k}>{inlineNodes(node.children, k, pair)}</em>;
      case "link":
        return (
          <a
            key={k}
            href={safeHref(node.href)}
            target="_blank"
            rel="noreferrer"
            className="text-primary underline underline-offset-2"
          >
            {inlineNodes(node.children, k, pair)}
          </a>
        );
      case "run":
        if (node.kind === "pcOpen") {
          pair.depth++;
          return null;
        }
        if (node.kind === "pcClose") {
          pair.depth = Math.max(0, pair.depth - 1);
          return null;
        }
        return <Fragment key={k}>{runNodes([node.run], k)}</Fragment>;
    }
  });
}

const HEADING = ["text-base font-semibold", "text-sm font-semibold", "text-sm font-medium"];

export interface EditionRunsProps {
  runs: readonly Run[];
  /** The block is written in Markdown. */
  markdown?: boolean;
}

export function EditionRuns({ runs, markdown }: EditionRunsProps) {
  const blocks = markdown ? markdownBlocks(runs) : null;
  if (!blocks) {
    return (
      <p
        className="text-sm whitespace-pre-wrap [overflow-wrap:anywhere]"
        translate="no"
        data-testid="edition-runs"
      >
        {runNodes(runs, "r")}
      </p>
    );
  }
  const pair = { depth: 0 };
  return (
    <div
      className="flex flex-col gap-2 text-sm [overflow-wrap:anywhere]"
      translate="no"
      data-testid="edition-markdown"
    >
      {blocks.map((block, i) => {
        const k = `b${i}`;
        switch (block.t) {
          case "paragraph":
            return <p key={k}>{inlineNodes(block.inlines, k, pair)}</p>;
          case "heading":
            return (
              <p
                key={k}
                role="heading"
                aria-level={block.level}
                className={HEADING[Math.min(block.level, 3) - 1]}
              >
                {inlineNodes(block.inlines, k, pair)}
              </p>
            );
          case "list": {
            const List = block.ordered ? "ol" : "ul";
            return (
              <List key={k} className={block.ordered ? "list-decimal pl-5" : "list-disc pl-5"}>
                {block.items.map((item, j) => (
                  <li key={`${k}-${j}`}>{inlineNodes(item, `${k}-${j}`, pair)}</li>
                ))}
              </List>
            );
          }
          case "code":
            return (
              <pre key={k} className="overflow-x-auto rounded bg-muted px-3 py-2 font-mono text-xs">
                {inlineNodes(block.inlines, k, pair)}
              </pre>
            );
        }
      })}
    </div>
  );
}
