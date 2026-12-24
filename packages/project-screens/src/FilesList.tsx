// The content files of a project, a row each: the file's name, its folder, its
// blocks and what the last check found in it. A row opens the file.

import { ChevronRight, FileText } from "lucide-react";
import { Button, EmptyState, SimpleTooltip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { opens, type ScreenNavigation, type ScreenTarget } from "./port";
import type { OverviewFileRow } from "./types";

export interface FilesListProps extends ScreenNavigation {
  rows: readonly OverviewFileRow[];
  /** The project waits to be set up: the empty state leads to setting it up. */
  setupPending?: boolean;
  /** The action in the empty list, such as adding files. */
  addFiles?: React.ReactNode;
  /** Show a file the Reader does not open: one with no blocks, or any when the host opens no Reader. */
  onPreviewFile?: (row: OverviewFileRow) => void;
}

export function FilesList({
  rows,
  setupPending,
  addFiles,
  onPreviewFile,
  navigate,
  canNavigate,
}: FilesListProps) {
  const nav: ScreenNavigation = { navigate, canNavigate };
  // A file opens in the Reader when the block cache holds blocks for it and
  // the host opens the Reader; otherwise in the preview, when there is one.
  const openFile = (row: OverviewFileRow): (() => void) | undefined => {
    const reader: ScreenTarget = { kind: "reader", path: row.relative };
    if (row.blocks > 0 && opens(nav, reader)) return () => navigate(reader);
    if (onPreviewFile) return () => onPreviewFile(row);
    return undefined;
  };
  if (rows.length === 0) {
    return (
      <div data-slot="overview-files-empty">
        <EmptyState
          icon={<FileText size={20} className="mx-auto" />}
          title={t("No content files yet")}
          action={
            setupPending
              ? opens(nav, { kind: "setup" }) && (
                  <Button size="sm" variant="outline" onClick={() => navigate({ kind: "setup" })}>
                    Set up the project
                  </Button>
                )
              : addFiles
          }
        />
      </div>
    );
  }
  return (
    <ul role="list" className="divide-y divide-border/60 border-y border-border/60">
      {rows.map((row) => (
        <FileRow key={row.relative} row={row} onOpen={openFile(row)} />
      ))}
    </ul>
  );
}

/** One content file: its name, its folder, its blocks and findings; the row opens it. */
function FileRow({ row, onOpen }: { row: OverviewFileRow; onOpen?: () => void }) {
  const slash = row.relative.lastIndexOf("/");
  const name = slash >= 0 ? row.relative.slice(slash + 1) : row.relative;
  const folder = slash >= 0 ? row.relative.slice(0, slash) : "";
  // The file name already carries its extension, so no format pill; and the
  // row itself opens the file rather than an Open link at its end.
  const body = (
    <div className="min-w-0 flex-1">
      {/* The full path shows while the pointer is on the name, so the
          tooltip never covers the rest of the row. */}
      <SimpleTooltip content={row.relative}>
        <span translate="no" className="inline-block max-w-full truncate align-bottom text-sm">
          {name}
        </span>
      </SimpleTooltip>
      <div className="flex min-w-0 items-baseline gap-1 text-[11px] text-muted-foreground">
        {folder && (
          <span translate="no" className="min-w-0 truncate">
            {folder}
            {" · "}
          </span>
        )}
        <span className="shrink-0 tabular-nums">
          {t("{count, plural, one {# block} other {# blocks}}", "a file's blocks on the Overview", {
            count: row.blocks,
          })}
        </span>
        {row.findings > 0 && (
          <span data-slot="overview-file-findings" className="shrink-0 tabular-nums">
            {" · "}
            {t(
              "{count, plural, one {# finding} other {# findings}}",
              "a file's findings on the Overview",
              { count: row.findings },
            )}
          </span>
        )}
      </div>
    </div>
  );
  return (
    <li data-slot="overview-file" data-path={row.relative}>
      {onOpen ? (
        <button
          type="button"
          data-slot="overview-file-open"
          onClick={onOpen}
          className="flex min-h-11 w-full items-center gap-3 rounded-md py-1.5 text-left hover:bg-accent/50 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
        >
          {body}
          <ChevronRight size={14} className="shrink-0 text-muted-foreground" aria-hidden />
        </button>
      ) : (
        <div className="flex min-h-11 items-center gap-3 py-1.5">{body}</div>
      )}
    </li>
  );
}
