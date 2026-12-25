import { useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { EditionText } from "@neokapi/editor";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import { parseEditionKey } from "@neokapi/kapi-format";
import { ErrorNotice, LayerCard, Skeleton } from "@neokapi/ui-primitives";
import { editionName, type PlaceText } from "@neokapi/ui-primitives/passage";
import { Languages, TriangleAlert } from "lucide-react";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";

export interface OtherLanguagesProps {
  projectId: string;
  stream: string;
  /** The text the page is at. */
  at: PlaceText;
  /** Opens the text in one of them. */
  onOpen: (edition: string) => void;
}

/**
 * The same text in the other languages, tones and channels it is written in. A
 * project can have many of them, so they are read when somebody opens the list.
 */
export function OtherLanguages(props: OtherLanguagesProps) {
  return (
    <LayerCard
      title={props.at.ref.edition ? t("Other languages") : t("Translations")}
      icon={<Languages size={12} className="mt-0.5 shrink-0 text-muted-foreground" aria-hidden />}
      dataSlot="text-languages"
      defaultOpen={false}
    >
      <Editions {...props} />
    </LayerCard>
  );
}

function Editions({ projectId, stream, at, onOpen }: OtherLanguagesProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const { locale: uiLocale } = useNeokapi();
  const ws = activeWorkspace?.slug ?? "";
  const list = useRef<HTMLUListElement>(null);
  const { doc, block } = at.unit.ref;
  const { data, error, isLoading } = useQuery({
    queryKey: ["text-languages", ws, projectId, stream, doc, block, at.unit.source.rev],
    queryFn: () => api.readTexts(ws, projectId, { doc, blocks: [block] }, stream),
    retry: false,
  });
  if (isLoading) return <Skeleton className="h-12" />;
  if (error) return <ErrorNotice error={error} title={t("The languages could not be read")} />;
  const read = data?.blocks[0];
  const others = Object.entries(read?.editions ?? {})
    .filter(([key, { text }]) => key !== at.ref.edition && text !== "")
    .map(([key, edition]) => ({ key, name: editionName(key, uiLocale), ...edition }))
    .sort((a, b) => a.name.localeCompare(b.name, uiLocale));
  if (others.length === 0) return <p className="text-muted-foreground">{t("None yet")}</p>;
  return (
    <ul ref={list} tabIndex={-1} className="-mx-2 outline-none">
      {others.map(({ key, name, text, codes, structures, stale }) => (
        <li key={key}>
          <button
            type="button"
            onClick={() => {
              // The language that opens leaves the list, and the keyboard stays in it.
              list.current?.focus({ preventScroll: true });
              onOpen(key);
            }}
            className="w-full rounded-md px-2 py-1.5 text-left transition-colors hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <span translate="no">{name}</span>
              {stale && (
                <span className="inline-flex items-center gap-1 text-warning-ink">
                  <TriangleAlert aria-hidden className="size-3" />
                  {t("Needs an update")}
                </span>
              )}
            </span>
            <EditionText
              text={text}
              codes={{ ...read?.codes, ...codes }}
              structures={structures}
              locale={parseEditionKey(key).locale}
              className="text-xs"
            />
          </button>
        </li>
      ))}
    </ul>
  );
}
