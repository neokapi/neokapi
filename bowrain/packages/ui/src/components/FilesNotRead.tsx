import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { One, Other, Plural, t } from "@neokapi/i18n-react/runtime";
import { ChangeButton } from "@neokapi/ui-primitives";
import { useApi } from "../context/ApiContext";
import { ErrorNotice } from "../errors";
import { useCallerPermissions } from "../hooks/useCallerPermissions";
import { ConfirmDialog } from "./ConfirmDialog";

export interface FilesNotReadProps {
  workspaceSlug: string;
  projectId: string;
  connectorId: string;
  /** How many files the connector's syncs stored that nothing has read yet. */
  files: number;
}

/**
 * The files of a connector that a sync left out of the reading for names and
 * terms, as it does for a first import, with the action that starts it. The
 * action shows the number of files and that it uses AI credits first.
 */
export function FilesNotRead({ workspaceSlug, projectId, connectorId, files }: FilesNotReadProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const { can } = useCallerPermissions(projectId);
  const [open, setOpen] = useState(false);
  const read = useMutation({
    mutationFn: () => api.readConnectorFiles(workspaceSlug, projectId, connectorId, files),
    onSettled: () => {
      setOpen(false);
      void queryClient.invalidateQueries({ queryKey: ["connector-status", workspaceSlug] });
    },
  });
  if (files <= 0) return null;
  return (
    <div className="text-muted-foreground mt-1 space-y-1 text-xs" data-testid="files-not-read">
      <div className="flex flex-wrap items-center gap-x-2">
        <span>
          <Plural count={files}>
            <One>{files} file not read for names and terms</One>
            <Other>{files} files not read for names and terms</Other>
          </Plural>
        </span>
        {can("translate") && (
          <ChangeButton
            size="xs"
            variant="outline"
            disabled={read.isPending}
            onClick={() => setOpen(true)}
          >
            {files === 1 ? t("Read it") : t("Read them")}
          </ChangeButton>
        )}
      </div>
      {read.error && <ErrorNotice error={read.error} />}
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title={t(
          "{count, plural, one {Read # file for names and terms?} other {Read # files for names and terms?}}",
          { count: files },
        )}
        description={t(
          "The AI reads each file and suggests the names and terms it finds. This uses AI credits, or your workspace's own AI key.",
        )}
        confirmLabel={t("Read files")}
        onConfirm={() => read.mutate()}
        loading={read.isPending}
      />
    </div>
  );
}
