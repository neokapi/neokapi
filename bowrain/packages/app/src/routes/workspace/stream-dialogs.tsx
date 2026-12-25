// The acts on a project's streams. The stream picker at the top of the page
// offers them while this is on the page, and each opens its dialog here.

import { useCallback, useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  StreamCreateDialog,
  StreamDiffView,
  StreamEditDialog,
  StreamMergeDialog,
  useApi,
  useStream,
  useStreamActions,
  type ProjectInfo,
  type StreamDiffResult,
  type StreamInfo,
  type StreamMergeResult,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { passagePage } from "../../passage-link";
import { voiceProfilesQueryOptions } from "../../queries";

export function StreamDialogs({
  ws,
  project,
  run,
}: {
  ws: string;
  project: ProjectInfo;
  /** Runs an act, says so when it fails, and reads the project again when it is done. */
  run: (act: () => Promise<void>) => Promise<void>;
}) {
  const api = useApi();
  const { setActiveStream } = useStream();
  const { data: voiceProfiles } = useQuery(voiceProfilesQueryOptions(api, ws));
  const streams = project.streams;

  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<StreamInfo | null>(null);
  const [merging, setMerging] = useState<{
    result: StreamMergeResult;
    stream: string;
    parent: string;
  } | null>(null);
  const [diff, setDiff] = useState<StreamDiffResult | null>(null);
  const [archiving, setArchiving] = useState<string | null>(null);

  const previewMerge = useCallback(
    (name: string) =>
      void run(async () => {
        const stream = streams?.find((s) => s.name === name);
        if (!stream) return;
        const result = await api.mergeStream(ws, project.id, name, true);
        setMerging({ result, stream: name, parent: stream.parent || "main" });
      }),
    [run, api, ws, project.id, streams],
  );
  const compare = useCallback(
    (name: string) =>
      void run(async () => {
        setDiff(await api.diffStream(ws, project.id, name));
      }),
    [run, api, ws, project.id],
  );
  const compareMore = (shown: StreamDiffResult) =>
    void run(async () => {
      const next = await api.diffStream(ws, project.id, shown.stream_name, shown.changes.length);
      // Nothing more to list: the streams have come closer since the first part.
      if (next.changes.length === 0) {
        setDiff(await api.diffStream(ws, project.id, shown.stream_name));
        return;
      }
      setDiff({ ...next, changes: [...shown.changes, ...next.changes] });
    });

  const { setActions } = useStreamActions();
  useEffect(() => {
    setActions({
      onCreateStream: () => setCreating(true),
      onEditStream: setEditing,
      onMergeStream: previewMerge,
      onDiffStream: compare,
      onDeleteStream: setArchiving,
    });
    return () => setActions({});
  }, [setActions, previewMerge, compare]);

  return (
    <>
      <StreamCreateDialog
        streams={streams ?? []}
        open={creating}
        onClose={() => setCreating(false)}
        onSubmit={(data) =>
          run(async () => {
            await api.createStream(ws, project.id, data);
            setCreating(false);
            setActiveStream(data.name);
          })
        }
        voiceProfiles={voiceProfiles}
      />
      <StreamEditDialog
        stream={editing}
        open={editing !== null}
        onClose={() => setEditing(null)}
        onSubmit={(data) =>
          run(async () => {
            if (!editing) return;
            await api.updateStream(ws, project.id, editing.name, data);
            setEditing(null);
          })
        }
        voiceProfiles={voiceProfiles}
      />
      {merging && (
        <StreamMergeDialog
          result={merging.result}
          streamName={merging.stream}
          parentName={merging.parent}
          open
          onConfirm={() =>
            run(async () => {
              await api.mergeStream(ws, project.id, merging.stream);
              setMerging(null);
              setActiveStream(merging.parent);
            })
          }
          onClose={() => setMerging(null)}
        />
      )}
      <Dialog open={diff !== null} onOpenChange={(open) => !open && setDiff(null)}>
        <DialogContent
          className="flex max-h-[85vh] flex-col sm:max-w-3xl"
          aria-describedby={undefined}
        >
          {diff && (
            <>
              <DialogHeader>
                <DialogTitle>
                  {t("{stream} compared with {parent}", {
                    stream: diff.stream_name,
                    parent: diff.parent_name,
                  })}
                </DialogTitle>
              </DialogHeader>
              <StreamDiffView
                diff={diff}
                sourceLocale={project.default_source_language}
                link={(place, stream, props) => (
                  <Link {...passagePage({ ws, projectId: project.id, stream }, place)} {...props} />
                )}
                onMore={() => compareMore(diff)}
              />
            </>
          )}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={archiving !== null}
        onOpenChange={(open) => !open && setArchiving(null)}
        title={t("Archive stream")}
        description={t("Archive “{name}”? You can restore it later.", { name: archiving ?? "" })}
        confirmLabel={t("Archive")}
        variant="destructive"
        onConfirm={() =>
          void run(async () => {
            if (!archiving) return;
            await api.deleteStream(ws, project.id, archiving);
            setArchiving(null);
            setActiveStream("main");
          })
        }
      />
    </>
  );
}
