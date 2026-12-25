import FormatPreview from "@neokapi/ui-primitives/components/preview/FormatPreview.tsx";
import type { BlockAttrs, ContentTree, PreviewHighlights } from "@neokapi/ui-primitives/preview";

/**
 * A document drawn by the view the apps use, so what the front page shows is
 * what the product draws.
 */
export function SamplePage({
  tree,
  highlights,
  side = "source",
  className = "",
}: {
  tree: ContentTree;
  highlights?: PreviewHighlights;
  side?: "source" | "nb";
  className?: string;
}) {
  const headings = new Set(tree.root.filter((b) => b.type === "heading").map((b) => b.id));
  const blockAttrs = (id: string): BlockAttrs => ({
    className: headings.has(id) ? "sample-heading" : "sample-text",
  });
  return (
    <div translate="no" className={`sample-page ${className}`}>
      <FormatPreview
        tree={tree}
        highlights={highlights}
        side={side}
        blockAttrs={blockAttrs}
        flush
        transition="none"
      />
    </div>
  );
}

/** The frame around a sample: a window with the document's path, or a title, on top. */
export function Frame({
  path,
  title,
  meta,
  children,
  className = "",
}: {
  path?: string;
  title?: string;
  meta?: string;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div
      className={`overflow-hidden rounded-2xl border border-border bg-card shadow-xl shadow-foreground/5 ${className}`}
    >
      <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-2.5 text-xs text-muted-foreground">
        {path ? (
          <span translate="no" className="truncate font-mono">
            {path}
          </span>
        ) : (
          <span className="truncate text-sm font-semibold text-foreground">{title}</span>
        )}
        {meta && <span className="shrink-0">{meta}</span>}
      </div>
      {children}
    </div>
  );
}

const NOTE_TONES = {
  finding: "border-destructive bg-destructive/8",
  question: "border-warning bg-warning/12",
  decision: "border-primary bg-primary/8",
  ready: "border-success bg-success/8",
} as const;

export type NoteTone = keyof typeof NOTE_TONES;

/** What is known about a sentence, set beside it. */
export function Note({
  tone,
  label,
  children,
}: {
  tone: NoteTone;
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div className={`rounded-r-lg border-l-2 px-3 py-2 text-sm leading-snug ${NOTE_TONES[tone]}`}>
      <span className="font-semibold">{label}</span>{" "}
      <span className="text-foreground/80">{children}</span>
    </div>
  );
}
