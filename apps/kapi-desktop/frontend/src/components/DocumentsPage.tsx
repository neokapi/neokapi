// Content → Documents: the project's content files, the ones with the most
// findings first. A file the block cache holds blocks for opens as a document;
// one it holds none for opens in the preview.

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Button,
  ErrorNotice,
  PageContainer,
  PageHeader,
  SubtitleShape,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { DocumentsTableShape, FilesList, type ScreenTarget } from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { useOverviewSummary } from "../hooks/useOverviewSummary";
import { desktopView, type OpenDocument } from "../lib/screenTargets";
import { qk } from "../lib/queryKeys";
import { FilePreview } from "./FilePreview";
import type { OverviewFileRow, OverviewSummary } from "../types/api";

export interface DocumentsPageProps {
  tabID: string;
  /** Pre-loaded summary for Storybook and tests, which reach no backend. */
  summary?: OverviewSummary;
  onNavigate: (view: string) => void;
  onOpenDocument: OpenDocument;
  /** The language a file opens in; undefined for its original. */
  languageOf?: (file: OverviewFileRow) => string | undefined;
  /** The project's folder is empty or matches a preset, so it waits to be set up. */
  setupPending?: boolean;
}

export function DocumentsPage({
  tabID,
  summary: given,
  onNavigate,
  onOpenDocument,
  languageOf,
  setupPending,
}: DocumentsPageProps) {
  const { summary, error } = useOverviewSummary(tabID, given);
  const [preview, setPreview] = useState<OverviewFileRow | null>(null);
  const files = summary?.file_rows ?? [];
  return (
    <PageContainer width="standard" data-slot="documents-page">
      <PageHeader
        help="documents"
        title={t("Documents")}
        subtitle={
          files.length > 0
            ? t("{count, plural, one {# file} other {# files}}", "under the title of Documents", {
                count: files.length,
              })
            : !summary && !error && <SubtitleShape />
        }
      />
      {summary ? (
        <FilesList
          rows={files}
          setupPending={setupPending}
          addFiles={<AddFilesButton tabID={tabID} />}
          onPreviewFile={setPreview}
          navigate={(target: ScreenTarget) => {
            if (target.kind !== "reader") return onNavigate(desktopView(target));
            const file = files.find((f) => f.relative === target.path);
            const edition = file && languageOf?.(file);
            onOpenDocument({ doc: target.path, ...(edition && { edition }) }, "content:documents");
          }}
        />
      ) : error ? (
        <ErrorNotice error={error} title={t("The project could not be read")} />
      ) : (
        <DocumentsTableShape />
      )}
      <FilePreview
        tabID={tabID}
        filePath={preview?.path ?? null}
        filename={preview?.relative ?? ""}
        onClose={() => setPreview(null)}
      />
    </PageContainer>
  );
}

/** Add files to the project through the operating system's dialog. */
export function AddFilesButton({ tabID }: { tabID: string }) {
  const qc = useQueryClient();
  return (
    <Button
      size="sm"
      variant="outline"
      data-slot="add-files"
      onClick={async () => {
        const added = await api.addFilesDialog(tabID, "");
        if (added && added.length > 0) {
          void qc.invalidateQueries({ queryKey: qk.overviewSummary(tabID) });
        }
      }}
    >
      Add files
    </Button>
  );
}
