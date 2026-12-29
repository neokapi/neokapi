// A document of a project, opened at a place in it, to read, to edit and to
// decide in any of its languages. This is what the link to a place opens, and
// what a screen that shows a passage opens for the rest of the document. What is
// known about the text at the place, and about the document, stands beside it.

import { useCallback, useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useBlocker, useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import type { ChangeOp, PassageAddress, PassageOnly } from "@neokapi/contract-types";
import { addNote, removeNote } from "@neokapi/editor";
import { t } from "@neokapi/i18n-react/runtime";
import { parseEditionKey, passageLink } from "@neokapi/kapi-format";
import { DocumentChecks, useDocumentText } from "@neokapi/project-screens";
import {
  AddTerm,
  ConfirmDialog,
  DownloadTranslation,
  OpenInDesktop,
  serverOrigin,
  TextContext,
  useApi,
  useContentChanges,
  useUserDisplayNames,
} from "@neokapi/ui";
import {
  ReviewLanguageSelect,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  ToggleGroup,
  ToggleGroupItem,
} from "@neokapi/ui-primitives";
import {
  DocumentView,
  type CanGoOn,
  type DocumentPanel,
  type PassageReading,
  type PlaceText,
} from "@neokapi/ui-primitives/passage";
import {
  documentWaitingQueryOptions,
  invalidateProjectQueries,
  projectQueryOptions,
} from "../../queries";
import { passagePage, usePassageAddress, usePassageOnly } from "../../passage-link";
import { usePlatform } from "../../platform";
import type { WorkspaceRouteContext } from "..";
import { useDocumentFixes } from "./document-fixes";
import { useDocumentTextPort } from "./document-text";
import { useStreamPassages } from "./passages";
import { useScreenNavigate } from "./project-screens-nav";
import { bowrainOpens, useProjectScreensPort } from "./project-screens-port";

/** Goes on from the text with the keyboard, where the button that was pressed leaves the panel. */
function toTheText() {
  document.querySelector<HTMLElement>("[data-passage-place]")?.focus({ preventScroll: true });
}

/** The page of a document, at the place its address names. */
export function DocumentRoute() {
  const at = usePassageAddress();
  const only = usePassageOnly();
  const { projectId = "", stream = "main" } = useParams({ strict: false });
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const platform = usePlatform();
  const ws = activeWorkspace.slug;
  const scope = useMemo(() => ({ ws, projectId, stream }), [ws, projectId, stream]);
  const read = useStreamPassages(scope);
  const port = useProjectScreensPort(scope);
  const { fixes, fixAll } = useDocumentFixes(scope);
  const { nameOf } = useUserDisplayNames();
  const navigate = useNavigate();
  const open = useScreenNavigate(scope);
  const api = useApi();
  const queries = useQueryClient();
  const { data: project } = useQuery(projectQueryOptions(api, ws, projectId, stream));
  const { data: waiting } = useQuery(
    documentWaitingQueryOptions(api, ws, { project: projectId, stream, document: at.doc }),
  );
  const [reading, setReading] = useState<PassageReading>("edition");
  const [beside, setBeside] = useState<"text" | "document">();
  const { apply } = useContentChanges(projectId);

  const texts = useDocumentTextPort(scope, project?.target_languages.length);
  const text = useDocumentText(texts, `${at.doc}#${at.block ?? ""}@${at.edition ?? ""}`);
  const { unsaved, hold } = text;
  const leaving = useBlocker({
    shouldBlockFn: () => unsaved,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  useEffect(() => {
    document.title = `${at.doc} · Bowrain`;
  }, [at.doc]);

  // The page stays where it is while the reader goes on in it, and the way back
  // leads to where the document was opened from.
  const show = useCallback(
    (only: PassageOnly | undefined, to: PassageAddress) => {
      // The words the reader is writing stay on the page until they are saved.
      if (unsaved) hold();
      else void navigate({ ...passagePage(scope, to, only), replace: true, resetScroll: false });
    },
    [navigate, scope, unsaved, hold],
  );
  const goTo = useCallback((to: PassageAddress) => show(only, to), [show, only]);
  const linkOf = useCallback(
    (to: PassageAddress) =>
      passageLink({
        ...to,
        server: serverOrigin(),
        workspace: ws,
        project: projectId,
        stream,
      }),
    [ws, projectId, stream],
  );
  const source = project?.default_source_language;
  const language = at.edition && parseEditionKey(at.edition).locale;
  const lanes = useMemo(
    () =>
      project
        ? [
            { language: project.default_source_language, source: true },
            ...project.target_languages.map((language) => ({
              language,
              ...(waiting?.get(language) && { pending: waiting.get(language) }),
            })),
          ]
        : [],
    [project, waiting],
  );

  const changeNotes = async (ops: ChangeOp[]) => {
    await apply(ops);
    invalidateProjectQueries(queries, ws, projectId);
  };

  // Words of the original can be added to the terms while its translation is written.
  const renderPlace = (place: PlaceText, canGoOn: CanGoOn) => {
    const parts = text.renderPlace(place, canGoOn);
    if (place.unit.fixed) return parts;
    return {
      ...parts,
      withOriginal: (
        <AddTerm
          projectId={projectId}
          stream={stream}
          at={place}
          onAdded={() => {
            void queries.invalidateQueries({ queryKey: ["review-context", ws, projectId] });
            invalidateProjectQueries(queries, ws, projectId);
          }}
        />
      ),
    };
  };

  const panel: DocumentPanel = {
    label: t("About the text"),
    render: (close, place, closeThen) => {
      const document = (
        <DocumentChecks
          port={port}
          path={at.doc}
          translation={at.edition && parseEditionKey(at.edition).locale}
          place={at.block}
          onPlace={(block) => {
            close();
            goTo({ doc: at.doc, block, ...(at.edition && { edition: at.edition }) });
          }}
          fixAll={fixAll}
          navigate={open}
          canNavigate={bowrainOpens}
        />
      );
      if (!place) return document;
      return (
        <Tabs
          // The original has its rules and findings under the document.
          value={beside ?? (at.edition ? "text" : "document")}
          onValueChange={(v) => setBeside(v as typeof beside)}
        >
          <TabsList className="mb-3">
            <TabsTrigger value="text">{t("This block")}</TabsTrigger>
            <TabsTrigger value="document">{t("Document")}</TabsTrigger>
          </TabsList>
          <TabsContent value="text">
            <TextContext
              projectId={projectId}
              stream={stream}
              at={place}
              onOpen={(edition) => {
                close();
                goTo({ doc: at.doc, block: place.ref.block, edition });
              }}
              onNote={(note) => changeNotes([addNote(place.ref.doc, place.ref.block, note)])}
              onRemoveNote={(id) => changeNotes([removeNote(place.ref.doc, place.ref.block, id)])}
              onUse={
                texts.rights(place).edit === "write"
                  ? (runs) => {
                      closeThen(toTheText);
                      void text.save(place, runs);
                    }
                  : undefined
              }
              onInsert={text.insert && ((words) => closeThen(() => text.insert?.(words)))}
            />
          </TabsContent>
          <TabsContent value="document">{document}</TabsContent>
        </Tabs>
      );
    },
  };

  return (
    <div className="mx-auto w-full max-w-6xl px-6 pb-6 max-sm:px-3">
      {platform.kind === "web" && <OpenInDesktop page={linkOf(at)} className="mt-4" />}
      <DocumentView
        at={at}
        read={read}
        onPlace={goTo}
        only={only}
        onOnly={show}
        linkOf={linkOf}
        nameOf={nameOf}
        fixes={fixes}
        renderPlace={renderPlace}
        reading={reading}
        panel={panel}
        actions={
          source && (
            <>
              {at.edition && (
                <ToggleGroup
                  type="single"
                  variant="outline"
                  size="sm"
                  aria-label={t("Show")}
                  value={reading}
                  onValueChange={(v) => v && setReading(v as PassageReading)}
                >
                  <ToggleGroupItem value="edition">
                    {t("Text", "how a text is shown")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="both">{t("With original")}</ToggleGroupItem>
                </ToggleGroup>
              )}
              <ReviewLanguageSelect
                size="sm"
                label={t("Language")}
                data-slot="document-language"
                lanes={lanes}
                value={language ?? source}
                onChange={(to) =>
                  goTo({
                    doc: at.doc,
                    ...(at.block && { block: at.block }),
                    ...(to !== source && { edition: to }),
                  })
                }
              />
              {project && language && (
                <DownloadTranslation
                  project={project}
                  stream={stream}
                  item={at.doc}
                  locale={language}
                  onOpenInBrowser={
                    platform.kind === "desktop"
                      ? () => platform.openExternal(linkOf({ doc: at.doc, edition: language }))
                      : undefined
                  }
                />
              )}
            </>
          )
        }
      />
      <ConfirmDialog
        open={leaving.status === "blocked"}
        onOpenChange={(open) => !open && leaving.reset?.()}
        onConfirm={() => leaving.proceed?.()}
        title={t("Leave without saving?")}
        description={t("The text you wrote is not saved.")}
        confirmLabel={t("Leave")}
        cancelLabel={t("Stay")}
      />
    </div>
  );
}
