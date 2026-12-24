// One item of the review queue, drawn with what decides it: a pane for each
// kind, on the project and stream the item is in.

import { useCallback, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import {
  ChangeDetail,
  ConflictDetail,
  CorrectionDetail,
  ErrorNotice,
  SourceDetail,
  StreamProvider,
  TermDetail,
  TranslationDetail,
  useApi,
  type Answered,
  type PassageAddress,
  type ProjectInfo,
} from "@neokapi/ui";
import { ListDetailPane, LoadingSpinner } from "@neokapi/ui-primitives";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { QuestionScreen, type QueueEntry } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { passagePage } from "../../passage-link";
import { projectQueryOptions } from "../../queries";
import { passageReader, useStreamPassages } from "./passages";
import { useProjectScreensPort, type ScreensScope } from "./project-screens-port";

export interface ReviewEntryProps {
  ws: string;
  entry: QueueEntry;
  /** The project and stream of the page, where the reader picked one. */
  picked?: { projectId: string; stream: string };
  /** The queue holds the item. An address can name one it does not. */
  waits: boolean;
  onAnswered: (answer: Answered) => void;
  onOpenChange: (changeId: string) => void;
  /** What to show when the item no longer waits. */
  gone: ReactNode;
}

/** The pane of an item, by its kind. */
export function ReviewEntry(props: ReviewEntryProps) {
  const { ws, entry, picked, waits, ...pane } = props;
  const api = useApi();
  const navigate = useNavigate();
  const readIn = useCallback(
    (projectId: string, stream: string) => passageReader(api, { ws, projectId, stream }),
    [api, ws],
  );

  if (entry.kind === "change") {
    return (
      <ChangeDetail
        {...pane}
        entry={entry}
        readOnly={!waits}
        readIn={readIn}
        onOpenDocumentIn={(projectId, stream, at) =>
          void navigate(passagePage({ ws, projectId, stream }, at))
        }
      />
    );
  }
  if (entry.correction) {
    return <Correction {...props} />;
  }
  const projectId = entry.project ?? picked?.projectId;
  if (!projectId) return <>{pane.gone}</>;
  const scope = { ws, projectId, stream: entry.stream ?? picked?.stream ?? "main" };
  if (entry.kind === "suggestion" && !entry.term) {
    return <Question {...props} scope={scope} />;
  }
  return <InProject {...props} scope={scope} />;
}

/** A word rule from corrections, which belongs to the workspace. */
function Correction({ ws, entry, picked, ...pane }: ReviewEntryProps) {
  const read = useStreamPassages({
    ws,
    projectId: picked?.projectId ?? "",
    stream: picked?.stream ?? "main",
  });
  const navigate = useNavigate();
  return (
    <CorrectionDetail
      {...pane}
      entry={entry}
      correction={entry.correction!}
      scope={picked}
      read={read}
      onOpenDocument={
        picked && ((at: PassageAddress) => void navigate(passagePage({ ws, ...picked }, at)))
      }
    />
  );
}

interface InProjectProps extends ReviewEntryProps {
  scope: ScreensScope;
}

/** The reader of the item's documents, and the way to open one. */
function useDocuments(scope: ScreensScope): {
  read: PassageRead;
  onOpenDocument: (at: PassageAddress) => void;
} {
  const { ws, projectId, stream } = scope;
  const read = useStreamPassages(scope);
  const navigate = useNavigate();
  const onOpenDocument = useCallback(
    (at: PassageAddress) => void navigate(passagePage({ ws, projectId, stream }, at)),
    [navigate, ws, projectId, stream],
  );
  return { read, onOpenDocument };
}

/** One question about the project's suggestions, as Decide asks it. */
function Question({ entry, scope, onAnswered, gone }: InProjectProps) {
  const port = useProjectScreensPort(scope);
  const { onOpenDocument } = useDocuments(scope);
  return (
    <QuestionScreen
      port={port}
      id={entry.id}
      gone={gone}
      onOpenDocument={onOpenDocument}
      onAnswered={(answer) => onAnswered({ outcome: answer === "later" ? "later" : "decided" })}
    />
  );
}

/** An item that is read with its project: a term, a source text, a translation. */
function InProject({ entry, scope, waits: _waits, picked: _picked, ws, ...pane }: InProjectProps) {
  const { projectId, stream } = scope;
  const api = useApi();
  const documents = useDocuments(scope);
  const {
    data: project,
    error,
    refetch,
  } = useQuery(projectQueryOptions(api, ws, projectId, stream));
  const shared = { ...pane, ...documents, entry };

  const body = (of: ProjectInfo) => {
    switch (entry.kind) {
      case "conflict":
        return <ConflictDetail {...shared} project={of} />;
      case "source":
        return <SourceDetail {...shared} project={of} />;
      default:
        return <TranslationDetail {...shared} project={of} stream={stream} />;
    }
  };
  if (entry.term) {
    return <TermDetail {...shared} projectId={projectId} stream={stream} item={entry.term.item} />;
  }
  if (error && !project) {
    return (
      <ListDetailPane>
        <ErrorNotice
          error={error}
          title={t("The project could not be read")}
          onRetry={() => void refetch()}
        />
      </ListDetailPane>
    );
  }
  if (!project) {
    return (
      <ListDetailPane>
        <LoadingSpinner />
      </ListDetailPane>
    );
  }
  return (
    <StreamProvider key={stream} initialStream={stream}>
      {body(project)}
    </StreamProvider>
  );
}
