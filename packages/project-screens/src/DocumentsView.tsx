// Content: the documents of a project, a row each, with a column for each of
// a few languages (page-patterns, a page that is one list). A name opens the
// document, and a cell opens it in the cell's language. The amber number opens
// what waits for approval there.
//
// The host reads the page and keeps the filter in its address. It draws the
// links, so that each is an address of its own.

import { useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { Upload } from "lucide-react";
import type { PassageCounts, PassageStanding } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import {
  ALL_LANGUAGES,
  Button,
  ChangeButton,
  EmptyState,
  ErrorNotice,
  FindField,
  LocaleLabel,
  PageContainer,
  PageHeader,
  ReviewLanguageSelect,
  SimpleTooltip,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
  formatLocale,
  uiLocaleTag,
  useChangesOff,
  SubtitleShape,
} from "@neokapi/ui-primitives";
import { StandingToggles } from "@neokapi/ui-primitives/passage";
import { MoreRows } from "./MoreRows";
import { DocumentsTableShape } from "./shapes";

/** How many texts of a document stand how in one language. */
export interface DocumentStanding {
  untranslated: number;
  waiting: number;
  rejected: number;
}

export interface DocumentItem {
  /** Names the document in its project. */
  name: string;
  /** The path shown, where the content was read from another file. */
  path?: string;
  /** The name of the collection it is in, where the list shows several. */
  collection?: string;
  /** The texts to translate, and the words in them. */
  texts: number;
  words: number;
  /** By language. Absent for a document that is not translated. */
  languages?: Record<string, DocumentStanding>;
}

/** What a link of the list opens. */
export interface DocumentTarget {
  name: string;
  /** The original, where there is none. */
  locale?: string;
  standing?: PassageStanding;
}

/** What the list is narrowed to. */
export interface DocumentsFilter {
  /** Words of the path. */
  text?: string;
  locale?: string;
  standing?: PassageStanding;
}

export interface DocumentsViewProps {
  /** The documents read so far, and nothing while the first page is in flight. */
  documents: readonly DocumentItem[] | undefined;
  /** How many documents there are, and the folder that holds them all. */
  total?: number;
  base?: string;
  error?: unknown;
  /**
   * Every language of the project, with what waits in it, in the order they are
   * offered. Where there is one, the host names it in the filter from the start.
   */
  languages: readonly { locale: string; waiting: number }[];
  /** The languages with a column. The first is the one a narrow page keeps. */
  columns: readonly string[];
  /** How the texts of the documents stand in the picked language. */
  counts?: PassageCounts;
  filter: DocumentsFilter;
  onFilter: (next: DocumentsFilter) => void;
  /** A filter of the host's own, before the language. */
  moreFilters?: ReactNode;
  /** Opens the choice of the languages the reader reviews. */
  onFollow?: () => void;
  /** The list is narrowed by a filter of the host's own. */
  narrowed?: boolean;
  /** Takes every filter off. */
  onShowAll: () => void;
  /** Draws a link to a document around `props.children`. */
  link: (to: DocumentTarget, props: DocumentLinkProps) => ReactElement;
  /** The acts on a document, in its last cell. */
  rowActions?: (document: DocumentItem) => ReactNode;
  /** Takes the files a person picks or drops. Absent where nobody may add one. */
  onUpload?: (files: File[]) => void;
  /** Files are on their way to the server. */
  uploading?: boolean;
  /** Says why the project has no document yet, where files are not uploaded. */
  empty?: ReactNode;
  /** Reads the next page. Absent on the last. */
  onMore?: () => void;
  loadingMore?: boolean;
  /** Other acts, beside the title. */
  actions?: ReactNode;
  /** What the last act did. */
  notice?: ReactNode;
  className?: string;
}

export interface DocumentLinkProps {
  className?: string;
  title?: string;
  "aria-label"?: string;
  "data-slot"?: string;
  children: ReactNode;
}

/** From which width of the page each language's column is there. */
const SHOWN = ["", "max-sm:hidden", "max-md:hidden", "max-lg:hidden", "max-xl:hidden"];

export function DocumentsView({
  documents,
  total = 0,
  base = "",
  error,
  languages,
  columns,
  counts,
  filter,
  onFilter,
  moreFilters,
  onFollow,
  narrowed = false,
  onShowAll,
  link,
  rowActions,
  onUpload,
  uploading = false,
  empty,
  onMore,
  loadingMore = false,
  actions,
  notice,
  className,
}: DocumentsViewProps) {
  const off = useChangesOff();
  const drop = useDrop(off === undefined ? onUpload : undefined);
  // The only language of a project is no choice, and narrows nothing.
  const choice = languages.length > 1;
  const filtered = narrowed || !!(filter.text || filter.standing || (choice && filter.locale));
  const none = documents?.length === 0;
  return (
    <PageContainer
      width="wide"
      data-slot="documents"
      // The names of files are content, which a host's session recording masks.
      data-sensitive=""
      className={className}
      {...drop.on}
    >
      <PageHeader
        className="mb-4"
        title={t("Documents")}
        subtitle={
          documents && total > 0 ? (
            <span className="tabular-nums">
              {t("{count, plural, one {# document} other {# documents}}", { count: total })}
              {base && (
                <>
                  {" · "}
                  <span translate="no">{base}</span>
                </>
              )}
            </span>
          ) : (
            !documents && !error && <SubtitleShape />
          )
        }
        actions={
          <>
            {actions}
            {onUpload && (
              <UploadButton onFiles={onUpload} busy={uploading} over={drop.over}>
                {uploading ? t("Uploading…") : t("Upload")}
              </UploadButton>
            )}
          </>
        }
      />
      <div role="status" data-slot="documents-notice" className="empty:hidden">
        {notice}
      </div>
      {(filtered || !none) && (
        <div
          data-slot="documents-filters"
          className="mb-3 flex flex-wrap items-center gap-2 max-sm:gap-y-3"
        >
          <FindField
            label={t("Find a document")}
            text={filter.text ?? ""}
            onText={(text) => onFilter({ ...filter, text: text || undefined })}
            className="max-sm:w-full"
          />
          {moreFilters}
          {choice && (
            <ReviewLanguageSelect
              size="sm"
              className="max-w-52"
              label={t("Language")}
              data-slot="documents-language"
              value={filter.locale ?? ALL_LANGUAGES}
              lanes={languages.map((l) => ({
                language: l.locale,
                ...(l.waiting > 0 && { pending: l.waiting }),
              }))}
              allowAll
              onFollow={onFollow}
              onChange={(l) =>
                onFilter({
                  ...filter,
                  locale: l === ALL_LANGUAGES ? undefined : l,
                  standing: undefined,
                })
              }
            />
          )}
          {filter.locale && (
            <StandingToggles
              counts={counts}
              standing={filter.standing}
              onStanding={(standing) => onFilter({ ...filter, standing })}
            />
          )}
        </div>
      )}
      {error ? (
        <ErrorNotice error={error} title={t("The documents could not be read")} />
      ) : !documents ? (
        <DocumentsTableShape languages={columns.length || 2} />
      ) : none ? (
        filtered ? (
          <EmptyState
            title={nothingLeft(filter)}
            action={
              <Button size="sm" variant="outline" onClick={onShowAll}>
                {t("Show every document")}
              </Button>
            }
          />
        ) : (
          (empty ?? (
            <EmptyState
              title={t("No documents yet")}
              action={
                onUpload && (
                  <UploadButton onFiles={onUpload} busy={uploading} variant="outline">
                    {t("Choose files")}
                  </UploadButton>
                )
              }
            />
          ))
        )
      ) : (
        <div
          className={cn(
            drop.over && "rounded-md outline-2 outline-offset-8 outline-solid outline-ring",
          )}
        >
          <Table aria-label={t("Documents")}>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="w-full pl-0">{t("Name")}</TableHead>
                <TableHead className="text-right max-lg:hidden">{t("Words")}</TableHead>
                {columns.map((locale, i) => (
                  <TableHead key={locale} className={cn("w-32 min-w-32", SHOWN[i] ?? "hidden")}>
                    <LocaleLabel locale={locale} hideCode className="block max-w-28 truncate" />
                  </TableHead>
                ))}
                {rowActions && (
                  <TableHead className="w-8 pr-0">
                    <span className="sr-only">{t("Actions")}</span>
                  </TableHead>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>
              {documents.map((d) => (
                <DocumentRow
                  key={d.name}
                  document={d}
                  base={base}
                  columns={columns}
                  filter={filter}
                  link={link}
                  actions={rowActions}
                />
              ))}
            </TableBody>
          </Table>
          {onMore && <More onMore={onMore} loading={loadingMore} />}
        </div>
      )}
    </PageContainer>
  );
}

/** What a narrowed list says when it kept no document. */
function nothingLeft({ text, standing }: DocumentsFilter): string {
  if (!text) {
    switch (standing) {
      case "waiting":
        return t("No document waits for approval.");
      case "rejected":
        return t("No document has a rejected block.");
      case "failing":
        return t("No document has a block that fails a check.");
      case "untranslated":
        return t("Every document is translated.");
    }
  }
  return t("Nothing found");
}

function DocumentRow({
  document: d,
  base,
  columns,
  filter,
  link,
  actions,
}: {
  document: DocumentItem;
  base: string;
  columns: readonly string[];
  filter: DocumentsFilter;
  link: DocumentsViewProps["link"];
  actions: DocumentsViewProps["rowActions"];
}) {
  const path = d.path || d.name;
  const slash = path.lastIndexOf("/") + 1;
  const folder = path.slice(path.startsWith(base) ? base.length : 0, Math.max(slash - 1, 0));
  const facts = [d.collection, folder].filter(Boolean);
  const picked = d.languages && filter.locale;
  return (
    <TableRow data-slot="document" data-document={d.name}>
      <TableCell className="h-11 max-w-0 py-1 pl-0">
        {link(
          {
            name: d.name,
            ...(picked && {
              locale: picked,
              ...(filter.standing && { standing: filter.standing }),
            }),
          },
          {
            "data-slot": "document-open",
            title: path,
            className:
              "flex min-w-0 flex-col rounded-sm hover:underline focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none",
            children: (
              <>
                <span translate="no" className="truncate">
                  {path.slice(slash)}
                </span>
                {facts.length > 0 && (
                  <span translate="no" className="truncate text-[11px] text-muted-foreground">
                    {facts.join(" · ")}
                  </span>
                )}
              </>
            ),
          },
        )}
      </TableCell>
      <TableCell className="py-1 text-right text-muted-foreground tabular-nums max-lg:hidden">
        {t("{count, number}", "how many words a document has", { count: d.words })}
      </TableCell>
      {columns.map((locale, i) => (
        <TableCell
          key={locale}
          data-slot="document-language"
          data-language={locale}
          className={cn("py-1", SHOWN[i] ?? "hidden")}
        >
          {d.languages?.[locale] && d.texts > 0 && (
            <Standing
              name={d.name}
              shown={path.slice(slash)}
              texts={d.texts}
              locale={locale}
              standing={d.languages[locale]}
              link={link}
            />
          )}
        </TableCell>
      ))}
      {actions && <TableCell className="py-1 pr-0 text-right">{actions(d)}</TableCell>}
    </TableRow>
  );
}

/** The share of `texts` that `n` is. Only all of them is 100%, and only none is 0%. */
export function share(n: number, texts: number): number {
  if (n >= texts) return 100;
  if (n <= 0) return 0;
  return Math.min(99, Math.max(1, Math.round((n / texts) * 100)));
}

/** Where a document's translation into one language stands: how much of it is there, and what waits. */
function Standing({
  name,
  shown,
  texts,
  locale,
  standing: { untranslated, waiting, rejected },
  link,
}: {
  name: string;
  shown: string;
  texts: number;
  locale: string;
  standing: DocumentStanding;
  link: DocumentsViewProps["link"];
}) {
  const approved = Math.max(texts - untranslated - waiting - rejected, 0);
  const translated = share(texts - untranslated, texts);
  const language = formatLocale(locale, { uiLocale: uiLocaleTag() }).name;
  const parts: [string, number, string][] = [
    ["bg-success", approved, t("Approved")],
    ["bg-warning", waiting, t("Waiting for approval")],
    ["bg-destructive", rejected, t("Rejected")],
    ["", untranslated, t("Not translated")],
  ];
  return (
    <SimpleTooltip
      content={
        <dl className="grid grid-cols-[auto_auto] gap-x-3 tabular-nums">
          {parts.map(
            ([, n, label]) =>
              n > 0 && (
                <div key={label} className="contents">
                  <dt>{label}</dt>
                  <dd className="text-right">{t("{count, number}", { count: n })}</dd>
                </div>
              ),
          )}
        </dl>
      }
    >
      <div className="w-28">
        <div className="flex items-baseline justify-between gap-2 text-xs tabular-nums">
          {link(
            { name, locale },
            {
              "data-slot": "document-translation",
              "aria-label": t("{document} in {language}, {percent}% translated", {
                document: shown,
                language,
                percent: translated,
              }),
              className:
                "rounded-sm hover:underline focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none",
              children: t("{percent}%", { percent: translated }),
            },
          )}
          {waiting > 0 &&
            link(
              { name, locale, standing: "waiting" },
              {
                "data-slot": "document-waiting",
                "aria-label": t(
                  "{count, plural, one {# block} other {# blocks}} of {document} waiting for approval in {language}",
                  { count: waiting, document: shown, language },
                ),
                className:
                  "rounded-sm font-medium text-warning-ink hover:underline focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none",
                children: t("{count, number}", { count: waiting }),
              },
            )}
        </div>
        <div aria-hidden className="mt-1 flex h-1 overflow-hidden rounded-full bg-muted">
          {parts.map(
            ([color, n, label]) =>
              color &&
              n > 0 && (
                <span key={label} className={color} style={{ width: `${(n / texts) * 100}%` }} />
              ),
          )}
        </div>
      </div>
    </SimpleTooltip>
  );
}

/** Reads the next page when the reader comes near the end of this one. */
function More({ onMore, loading }: { onMore: () => void; loading: boolean }) {
  const end = useRef<HTMLDivElement>(null);
  const more = useRef(onMore);
  more.current = onMore;
  useEffect(() => {
    if (loading || !end.current || typeof IntersectionObserver === "undefined") return;
    const seen = new IntersectionObserver(
      ([e]) => {
        if (e?.isIntersecting) more.current();
      },
      { rootMargin: "400px" },
    );
    seen.observe(end.current);
    return () => seen.disconnect();
  }, [loading]);
  return (
    <div ref={end} className="pt-3 text-center">
      <MoreRows loading={loading} onMore={onMore} />
    </div>
  );
}

/** A button that asks for files, and lights up while some are dragged over the page. */
function UploadButton({
  onFiles,
  busy,
  over = false,
  variant,
  children,
}: {
  onFiles: (files: File[]) => void;
  busy: boolean;
  over?: boolean;
  variant?: "outline";
  children: ReactNode;
}) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <input
        ref={input}
        type="file"
        multiple
        hidden
        data-slot="upload-files"
        onChange={(e) => {
          const files = [...(e.target.files ?? [])];
          e.target.value = "";
          if (files.length > 0) onFiles(files);
        }}
      />
      <ChangeButton
        size="sm"
        variant={variant}
        disabled={busy}
        data-slot="upload"
        className={cn(over && "ring-2 ring-ring ring-offset-2 ring-offset-background")}
        onClick={() => input.current?.click()}
      >
        <Upload aria-hidden />
        {children}
      </ChangeButton>
    </>
  );
}

/** Takes files that are dropped anywhere on the page. */
function useDrop(onFiles: ((files: File[]) => void) | undefined) {
  const [over, setOver] = useState(false);
  if (!onFiles) return { over: false, on: {} };
  const holdsFiles = (e: React.DragEvent) => e.dataTransfer.types.includes("Files");
  return {
    over,
    on: {
      onDragOver: (e: React.DragEvent) => {
        if (!holdsFiles(e)) return;
        e.preventDefault();
        setOver(true);
      },
      onDragLeave: (e: React.DragEvent<HTMLElement>) => {
        // Going from one part of the page to another is not leaving it.
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false);
      },
      onDrop: (e: React.DragEvent) => {
        if (!holdsFiles(e)) return;
        e.preventDefault();
        setOver(false);
        const files = [...e.dataTransfer.files];
        if (files.length > 0) onFiles(files);
      },
    },
  };
}
