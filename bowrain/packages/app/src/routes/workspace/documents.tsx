// Content: the documents of the picked project in one list, with a column for
// each of a few languages. Each opens on the document page. The collection, the
// language and what the texts are narrowed to are in the address.

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useLocation, useNavigate, useRouteContext, useSearch } from "@tanstack/react-router";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  DocumentsView,
  type DocumentItem,
  type DocumentLinkProps,
  type DocumentTarget,
  type DocumentsFilter,
} from "@neokapi/project-screens";
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  CollectionSelect,
  ConfirmDialog,
  CreateCollectionDialog,
  FilePreview,
  OpenInDesktop,
  ReviewLanguagesDialog,
  isEditableCollection,
  useApi,
  useCallerPermissions,
  type CollectionInfo,
  type UploadFilesResult,
} from "@neokapi/ui";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  EmptyState,
  LocaleLabel,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Eye, MoreHorizontal, Trash2, X } from "lucide-react";
import {
  documentsQueryOptions,
  invalidateProjectQueries,
  invalidateReviewLanguages,
  projectQueryOptions,
  voiceProfilesQueryOptions,
} from "../../queries";
import { passagePage } from "../../passage-link";
import { usePlatform } from "../../platform";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";
import type { DocumentsSearch } from "./documents-address";
import { StreamDialogs } from "./stream-dialogs";

export function DocumentsRoute() {
  const api = useApi();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const platform = usePlatform();
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const { data: project } = useSuspenseQuery(projectQueryOptions(api, ws, projectId, stream));
  const { data: held, can } = useCallerPermissions(projectId);
  const { data: voiceProfiles } = useQuery(voiceProfilesQueryOptions(api, ws));

  useEffect(() => {
    document.title = `${t("Documents")} · ${project.name} · Bowrain`;
  }, [project.name]);

  const search = useSearch({ strict: false }) as DocumentsSearch;
  const here = useLocation({ select: (l) => l.href });
  const text = useLocation({ select: (l) => l.state.find });
  // A language the project has dropped is no filter, and the only one is always it.
  const langs = project.target_languages;
  const locale = langs.length === 1 ? langs[0] : langs.find((l) => l === search.locale);
  const standing = locale ? search.show : undefined;
  const { collection, preview } = search;

  const collections = project.collections ?? [];
  const picked = collections.find((c) => c.id === collection);
  const rest = collections.find((c) => c.is_default);

  const list = useInfiniteQuery(
    documentsQueryOptions(api, ws, projectId, stream, {
      ...(collection !== undefined && { collection }),
      ...(text && { text }),
      ...(locale && { locale }),
      ...(standing && { standing }),
    }),
  );
  const pages = list.data?.pages;
  const documents = useMemo(() => {
    if (!pages) return undefined;
    const names = new Map(project.collections?.map((c) => [c.id, c.is_default ? "" : c.name]));
    // A page read after a document was added can hold one of the page before.
    const seen = new Set<string>();
    return pages
      .flatMap((p) => p.documents)
      .filter((d) => !seen.has(d.name) && seen.add(d.name))
      .map((d) => ({
        ...d,
        collection: collection === undefined ? names.get(d.collection_id ?? "") : undefined,
      }));
  }, [pages, project.collections, collection]);

  // The page stays where it is while a filter changes. An open preview is a
  // step the way back undoes.
  const go = (next: DocumentsSearch, find = text, replace = true) =>
    void navigate({
      to: "/$workspace/content",
      params: { workspace: ws },
      search: { ...inProject(projectId, stream), ...next },
      state: find ? { find } : {},
      replace,
      resetScroll: false,
    });
  const narrowed = { collection, locale, show: standing };
  const setPreview = (name: string | undefined) =>
    go({ ...narrowed, preview: name }, text, name === undefined);
  const onFilter = (f: DocumentsFilter) =>
    go({ collection, locale: f.locale, show: f.standing }, f.text ?? "");

  // What the last act did, and why one failed.
  const arrived = useLocation({ select: (l) => l.state.upload });
  const [failed, setFailed] = useState(arrived?.failed);
  const [uploaded, setUploaded] = useState(arrived?.result);
  const [uploading, setUploading] = useState(false);
  const run = async (act: () => Promise<unknown>) => {
    setFailed(undefined);
    try {
      await act();
      invalidateProjectQueries(qc, ws, projectId);
    } catch (err) {
      setFailed(err instanceof Error ? err.message : String(err));
    }
  };

  const manages = !!held && can("manage_files");
  // A file goes to the picked collection, and to the one for the rest when none is.
  const into = picked ?? rest;
  const takesFiles =
    manages && (into ? isEditableCollection(into) : project.editable !== false && !collection);
  const upload = async (files: File[]) => {
    setUploading(true);
    await run(async () =>
      setUploaded(
        picked
          ? await api.uploadToCollection(ws, projectId, picked.id, files, stream)
          : await api.uploadFiles(ws, projectId, files, stream),
      ),
    );
    setUploading(false);
  };
  const removable = (d: DocumentItem & { collection_id?: string }) => {
    const holds = collections.find((c) => c.id === d.collection_id);
    return manages && project.editable !== false && (!holds || isEditableCollection(holds));
  };

  const [removing, setRemoving] = useState<string>();
  const [collectionForm, setCollectionForm] = useState<{ edit?: CollectionInfo }>();
  const [deleting, setDeleting] = useState<CollectionInfo>();
  const [following, setFollowing] = useState(false);

  const params = { workspace: ws, projectId, stream };
  const link = (to: DocumentTarget, props: DocumentLinkProps) => (
    <Link
      {...passagePage(
        { ws, projectId, stream },
        { doc: to.name, ...(to.locale && { edition: to.locale }) },
        { standing: to.standing },
      )}
      {...props}
    />
  );
  const shown = preview ? documents?.find((d) => d.name === preview) : undefined;
  const [first] = pages ?? [];

  return (
    <>
      <DocumentsView
        documents={documents}
        total={first?.total}
        base={first?.base}
        error={list.isError && !pages ? list.error : undefined}
        languages={first?.languages ?? langs.map((locale) => ({ locale, waiting: 0 }))}
        columns={first?.columns ?? []}
        counts={locale ? first?.counts : undefined}
        filter={{ text, locale, standing }}
        onFilter={onFilter}
        narrowed={collection !== undefined}
        onShowAll={() => go({}, "")}
        onFollow={() => setFollowing(true)}
        moreFilters={
          <CollectionSelect
            collections={collections}
            value={collection}
            onChange={(id) => go({ collection: id, locale, show: standing })}
            {...(manages && {
              onCreate: () => setCollectionForm({}),
              onEdit: (c) => setCollectionForm({ edit: c }),
              onDelete: setDeleting,
            })}
          />
        }
        link={link}
        rowActions={(d) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                data-slot="document-actions"
                aria-label={t("Actions for {document}", { document: d.path || d.name })}
              >
                <MoreHorizontal aria-hidden />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onClick={() => setPreview(d.name)}>
                <Eye aria-hidden />
                {t("Preview")}
              </DropdownMenuItem>
              {removable(d) && (
                <DropdownMenuItem variant="destructive" onClick={() => setRemoving(d.name)}>
                  <Trash2 aria-hidden />
                  {t("Remove")}
                </DropdownMenuItem>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        onUpload={takesFiles ? (files) => void upload(files) : undefined}
        uploading={uploading}
        empty={
          !takesFiles && (
            <EmptyState
              title={t("No documents yet")}
              description={
                project.editable === false ? t("They come with the next sync.") : undefined
              }
            />
          )
        }
        onMore={
          list.hasNextPage ? () => void list.fetchNextPage({ cancelRefetch: false }) : undefined
        }
        loadingMore={list.isFetchingNextPage}
        notice={
          <>
            {platform.kind === "web" && <OpenInDesktop page={window.location.origin + here} />}
            {failed && (
              <Notice
                data-testid="action-error-alert"
                title={t("That did not go through")}
                onDismiss={() => setFailed(undefined)}
              >
                {failed}
              </Notice>
            )}
            {uploaded && <Uploaded result={uploaded} onDismiss={() => setUploaded(undefined)} />}
          </>
        }
      />
      <FilePreview
        projectId={projectId}
        itemName={preview ?? null}
        format={shown?.format}
        sourcePath={shown?.path}
        collection={collections.find((c) => c.id === shown?.collection_id)}
        targetLocales={project.target_languages}
        sourceLocale={project.default_source_language}
        onClose={() => setPreview(undefined)}
        onOpenTranslate={(name) =>
          void navigate({
            to: "/$workspace/p/$projectId/s/$stream/translate/$",
            params: { ...params, _splat: name },
          })
        }
        onOpenReview={(name) =>
          void navigate({
            to: "/$workspace/review",
            params: { workspace: ws },
            search: { ...inProject(projectId, stream), document: name },
          })
        }
        onOpenPreProcess={(name) =>
          void navigate({
            to: "/$workspace/p/$projectId/s/$stream/pre-process/$",
            params: { ...params, _splat: name },
          })
        }
      />
      <ReviewLanguagesDialog
        workspaceSlug={ws}
        projectId={projectId}
        open={following}
        onClose={() => setFollowing(false)}
        onSaved={() => invalidateReviewLanguages(qc, ws, projectId)}
      />
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
        title={t("Remove {document}?", { document: removing?.split("/").pop() ?? "" })}
        description={t("Its translations go with it.")}
        confirmLabel={t("Remove")}
        variant="destructive"
        onConfirm={() => {
          setRemoving(undefined);
          if (removing) void run(() => api.removeFile(ws, projectId, removing, stream));
        }}
      />
      <CreateCollectionDialog
        open={collectionForm !== undefined}
        onClose={() => setCollectionForm(undefined)}
        editCollection={collectionForm?.edit}
        voiceProfiles={voiceProfiles}
        onSubmit={(data) =>
          void run(async () => {
            const edit = collectionForm?.edit;
            if (edit) await api.updateCollection(ws, projectId, edit.id, data);
            else await api.createCollection(ws, projectId, data);
            setCollectionForm(undefined);
          })
        }
      />
      <ConfirmDialog
        open={deleting !== undefined}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={t("Delete the collection {name}?", { name: deleting?.name ?? "" })}
        description={t("Its documents stay in the project, in no collection.")}
        confirmLabel={t("Delete")}
        variant="destructive"
        onConfirm={() => {
          setDeleting(undefined);
          if (!deleting) return;
          void run(async () => {
            await api.deleteCollection(ws, projectId, deleting.id);
            go({ locale, show: standing });
          });
        }}
      />
      <StreamDialogs ws={ws} project={project} run={run} />
    </>
  );
}

/** What an act did or why it failed, until the person closes it. */
function Notice({
  title,
  variant = "destructive",
  onDismiss,
  children,
  ...props
}: {
  title: string;
  variant?: "destructive" | "warning";
  onDismiss: () => void;
  children: ReactNode;
  "data-testid": string;
}) {
  return (
    <Alert variant={variant} className="relative mb-3 pr-10" {...props}>
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{children}</AlertDescription>
      <Button
        variant="ghost"
        size="icon-xs"
        className="absolute top-2 right-2"
        aria-label={t("Dismiss")}
        onClick={onDismiss}
      >
        <X aria-hidden />
      </Button>
    </Alert>
  );
}

/** What an upload left out: files it could not read, and translations the project kept its own for. */
function Uploaded({
  result: { skipped = [], not_taken = [] },
  onDismiss,
}: {
  result: UploadFilesResult;
  onDismiss: () => void;
}) {
  return (
    <>
      {skipped.length > 0 && (
        <Notice
          data-testid="upload-skipped-alert"
          title={t("{count, plural, one {# file was not added} other {# files were not added}}", {
            count: skipped.length,
          })}
          onDismiss={onDismiss}
        >
          <ul className="list-disc pl-4">
            {skipped.map((f) => (
              <li key={f.name}>
                <span className="font-medium" translate="no">
                  {f.name}
                </span>
                {": "}
                {f.reason}
              </li>
            ))}
          </ul>
        </Notice>
      )}
      {not_taken.length > 0 && (
        <Notice
          data-testid="upload-not-taken-alert"
          variant="warning"
          title={t(
            "{count, plural, one {# translation was not taken} other {# translations were not taken}}",
            { count: not_taken.length },
          )}
          onDismiss={onDismiss}
        >
          <ul className="list-disc pl-4">
            {notTakenGroups(not_taken).map((g) => (
              <li key={`${g.locale}\u0000${g.reason}`}>
                <LocaleLabel locale={g.locale} hideCode className="font-medium" />
                {` (${g.count}): ${g.reason}`}
              </li>
            ))}
          </ul>
        </Notice>
      )}
    </>
  );
}

type NotTaken = NonNullable<UploadFilesResult["not_taken"]>;

/** The translations an upload did not take, counted by language and reason. */
function notTakenGroups(notTaken: NotTaken): { locale: string; reason: string; count: number }[] {
  const groups = new Map<string, { locale: string; reason: string; count: number }>();
  for (const { locale, reason } of notTaken) {
    const key = `${locale}\u0000${reason}`;
    const g = groups.get(key) ?? { locale, reason, count: 0 };
    g.count += 1;
    groups.set(key, g);
  }
  return [...groups.values()].sort(
    (a, b) => a.locale.localeCompare(b.locale) || a.reason.localeCompare(b.reason),
  );
}
