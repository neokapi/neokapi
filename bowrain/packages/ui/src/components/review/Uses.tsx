import { useQuery } from "@tanstack/react-query";
import type { PassageAddress, PassageMarkKind } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { Skeleton } from "@neokapi/ui-primitives";
import { PassagePlaces, type PassageRead } from "@neokapi/ui-primitives/passage";
import { useApi } from "../../context/ApiContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ErrorNotice } from "../../errors";
import { NoPlace } from "./entryDetail";

export interface UsesProps {
  projectId: string;
  stream: string;
  /** The wordings to look for. */
  forms: string[];
  read: PassageRead;
  onOpenDocument?: (at: PassageAddress) => void;
}

/** The place is read for its sentence, and not for what the checks found in it. */
const NO_MARKS: PassageMarkKind[] = [];

/** Where the project's source writes a wording, one place at a time in its document. */
export function Uses({ projectId, stream, forms, read, onOpenDocument }: UsesProps) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const asked = forms.map((f) => f.trim()).filter(Boolean);
  const { data, error, refetch } = useQuery({
    queryKey: ["context-uses", ws, projectId, stream, asked],
    queryFn: () => api.getContextUses(ws, projectId, asked, stream),
    enabled: !!ws && asked.length > 0,
    staleTime: 60_000,
    retry: false,
  });

  if (asked.length === 0) return null;
  if (error) {
    return (
      <ErrorNotice
        error={error}
        title={t("The project could not be searched")}
        onRetry={() => void refetch()}
      />
    );
  }
  if (!data) {
    return (
      <div role="status">
        <span className="sr-only">Looking for where it is written</span>
        <Skeleton className="h-20" />
      </div>
    );
  }
  if (!data.places?.length) {
    return (
      <NoPlace>
        {data.complete
          ? t("No block in the project writes “{wording}”.", { wording: asked[0] })
          : t("The part of the project that was searched does not write “{wording}”.", {
              wording: asked[0],
            })}
      </NoPlace>
    );
  }
  return (
    <PassagePlaces
      label={
        data.complete
          ? t("{count, plural, one {Written in # block} other {Written in # blocks}}", {
              count: data.blocks,
            })
          : t(
              "{count, plural, one {Written in at least # block} other {Written in at least # blocks}}",
              {
                count: data.blocks,
              },
            )
      }
      places={data.places}
      read={read}
      marks={NO_MARKS}
      showStatus={false}
      onOpenDocument={onOpenDocument}
      className="border-t border-border pt-3"
    />
  );
}
