import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Skeleton,
  downloadBlob,
} from "@neokapi/ui-primitives";
import { Download } from "lucide-react";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ApiError } from "../../errors/ApiError";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { useCallerPermissions } from "../../hooks/useCallerPermissions";
import { useLocales } from "../../hooks/useLocales";
import type { FileTranslation, ProjectInfo, TranslatedFileRequest } from "../../types/api";
import { isUploadedDocument } from "../CollectionSelect";

/** How the texts of a chosen file compare with the document's. */
interface Difference {
  file: File;
  matched: number;
  inFile: number;
  inDocument: number;
}

/**
 * Gets an uploaded document back in another language. The server keeps the texts
 * of a document and not its file, so the person chooses the original again, and
 * the translation is written into it. Neither file is stored.
 *
 * It draws nothing for a document of a repository or another connected place,
 * which gets its translations delivered, or in a language the person can't read.
 */
export function DownloadTranslation({
  project,
  stream,
  item,
  locale,
  onOpenInBrowser,
}: {
  project: ProjectInfo;
  stream?: string;
  /** The document's name in the project. */
  item: string;
  /** The language to get it in. */
  locale: string;
  /** Opens the page in a browser, for an app whose window can't save a file. */
  onOpenInBrowser?: () => void;
}) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const { data: held, can } = useCallerPermissions(project.id);
  const { data: document } = useQuery({
    queryKey: ["project", ws, project.id, stream, "item", item],
    queryFn: () => api.getItem(ws, project.id, item, stream),
    enabled: !!ws,
    staleTime: 30_000,
  });
  const [open, setOpen] = useState(false);
  if (!held || !can("view_content", locale)) return null;
  if (!document || !isUploadedDocument(project, document.collection_id)) return null;
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        data-slot="download-translation"
        onClick={onOpenInBrowser ?? (() => setOpen(true))}
      >
        <Download aria-hidden />
        {t("Download translation")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-md" data-slot="download-translation-dialog">
          {open && (
            <FromOriginal
              projectId={project.id}
              request={{ item, locale, stream }}
              onClose={() => setOpen(false)}
            />
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}

function FromOriginal({
  projectId,
  request,
  onClose,
}: {
  projectId: string;
  request: TranslatedFileRequest;
  onClose: () => void;
}) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const { getDisplayName } = useLocales();
  const ws = activeWorkspace?.slug ?? "";
  const input = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [differs, setDiffers] = useState<Difference>();
  const [failed, setFailed] = useState<unknown>();
  const [saved, setSaved] = useState<{ name: string; texts: number; translated: number }>();

  const { data: about, error } = useQuery({
    queryKey: ["file-translation", ws, projectId, request],
    queryFn: () => api.getFileTranslation(ws, projectId, request),
    enabled: !!ws,
    // What is approved can have changed since the dialog was last open.
    gcTime: 0,
  });

  const translate = async (file: File, partial?: boolean) => {
    setBusy(true);
    setDiffers(undefined);
    setFailed(undefined);
    try {
      const got = await api.translateFile(ws, projectId, request, file, partial);
      const name = about?.file_name ?? file.name;
      downloadBlob(name, got.content);
      setSaved({ name, texts: got.texts, translated: got.translated });
    } catch (e) {
      const counts = differenceIn(e);
      if (counts) setDiffers({ file, ...counts });
      else setFailed(e);
    } finally {
      setBusy(false);
    }
  };

  const ready = !!about?.writable && about.translated > 0;
  const choose = (label: string, variant?: "outline") => (
    <Button variant={variant} disabled={busy} onClick={() => input.current?.click()}>
      {label}
    </Button>
  );
  return (
    <>
      <DialogHeader>
        <DialogTitle>{t("Download translation")}</DialogTitle>
        <DialogDescription className="break-words">
          {t("{document} in {language}", {
            document: request.item,
            language: getDisplayName(request.locale),
          })}
        </DialogDescription>
      </DialogHeader>

      <input
        ref={input}
        type="file"
        hidden
        data-slot="original-file"
        onChange={(e) => {
          const file = e.target.files?.[0];
          e.target.value = "";
          if (file) void translate(file);
        }}
      />

      <div className="space-y-3 text-sm" role="status">
        {saved ? (
          <>
            <p className="font-medium break-words">
              {t("{name} is in your downloads.", { name: saved.name })}
            </p>
            <Counts texts={saved.texts} translated={saved.translated} waiting={0} />
          </>
        ) : differs ? (
          <Differs {...differs} />
        ) : about ? (
          <>
            <Ready about={about} />
            {ready && !failed && (
              <p className="text-muted-foreground">
                {busy
                  ? t("Writing the translation…")
                  : t(
                      "Choose the file this document was uploaded from. The translation is written into it, and Bowrain keeps no copy.",
                    )}
              </p>
            )}
          </>
        ) : (
          !error && <Skeleton className="h-5 w-2/3" />
        )}
        {!!failed && <Refused error={failed} />}
        {error && <ErrorNotice error={error} />}
      </div>

      <DialogFooter>
        {saved ? (
          <Button onClick={onClose}>{t("Done")}</Button>
        ) : differs ? (
          <>
            {choose(t("Choose another file"), differs.matched > 0 ? "outline" : undefined)}
            {differs.matched > 0 && (
              <Button disabled={busy} onClick={() => void translate(differs.file, true)}>
                {t("Download anyway")}
              </Button>
            )}
          </>
        ) : ready ? (
          choose(failed ? t("Choose another file") : t("Choose the original file"))
        ) : (
          (about || error) && (
            <Button variant="outline" onClick={onClose}>
              {t("Close")}
            </Button>
          )
        )}
      </DialogFooter>
    </>
  );
}

/** What the file would get, before it is chosen. */
function Ready({ about }: { about: FileTranslation }) {
  if (!about.writable) {
    return <p>{t("Bowrain reads files of this kind and can't write them.")}</p>;
  }
  if (about.translated === 0) {
    return (
      <>
        <p className="font-medium">{t("No translation is ready yet.")}</p>
        {about.waiting > 0 && (
          <p className="text-muted-foreground">
            {t(
              "{count, plural, one {# block waits for review.} other {# blocks wait for review.}}",
              {
                count: about.waiting,
              },
            )}
          </p>
        )}
      </>
    );
  }
  return <Counts {...about} />;
}

/** How much of a file is translated, and what becomes of the rest. */
function Counts({
  texts,
  translated,
  waiting,
}: Pick<FileTranslation, "texts" | "translated" | "waiting">) {
  return (
    <ul className="space-y-1">
      <li>
        {t("{translated} of {blocks, plural, one {# block} other {# blocks}} translated", {
          translated,
          blocks: texts,
        })}
      </li>
      {waiting > 0 && (
        <li className="text-muted-foreground">
          {t("{count, plural, one {# waits for review} other {# wait for review}}", {
            count: waiting,
          })}
        </li>
      )}
      {translated < texts && (
        <li className="text-muted-foreground">{t("The rest stays in the original language.")}</li>
      )}
    </ul>
  );
}

function Differs({ matched, inFile, inDocument }: Difference) {
  return (
    <>
      <p className="font-medium">
        {matched > 0
          ? t("This file differs from the document.")
          : t("This file has none of the document's blocks.")}
      </p>
      <ul className="space-y-1">
        <li>
          {t(
            "{matched} of {blocks, plural, one {# block in this file matches} other {# blocks in this file match}} the document",
            { matched, blocks: inFile },
          )}
        </li>
        <li className="text-muted-foreground">
          {t("The document has {blocks, plural, one {# block} other {# blocks}}", {
            blocks: inDocument,
          })}
        </li>
      </ul>
      {matched > 0 && (
        <p className="text-muted-foreground">
          {t("Only the blocks that match get their translation.")}
        </p>
      )}
    </>
  );
}

function Refused({ error }: { error: unknown }) {
  const said = refusal(error);
  if (!said) return <ErrorNotice error={error} />;
  return (
    <p role="alert" className="text-destructive">
      {said}
    </p>
  );
}

/** What is wrong with a chosen file, in words, for the reasons a person can act on. */
function refusal(error: unknown): string | undefined {
  switch (error instanceof ApiError ? error.code : undefined) {
    case "file_unreadable":
      return t("This file can't be read.");
    case "file_unwritable":
      return t("The translation can't be written into this file.");
    case "file_in_other_language":
      return t("This file already contains a translation into another language.");
    case "nothing_translated":
      return t("No translation is ready yet.");
  }
}

function differenceIn(error: unknown): Omit<Difference, "file"> | undefined {
  if (!(error instanceof ApiError) || error.code !== "file_differs") return undefined;
  const { matched, in_file, in_document } = error.details ?? {};
  return { matched: Number(matched), inFile: Number(in_file), inDocument: Number(in_document) };
}
