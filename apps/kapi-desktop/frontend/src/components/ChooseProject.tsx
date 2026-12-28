// What a page about one project shows while "All projects" is picked: one
// line that says a project comes first, and the projects, each opening that
// page of its own.

import { FolderOpen } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  EmptyState,
  ItemCard,
  LoadingFrame,
  TextShape,
  PageContainer,
  PageHeader,
} from "@neokapi/ui-primitives";
import { placeLabel, type Place } from "../lib/places";
import { lastSegment } from "./WorkspaceProjectRow";
import type { WorkspaceHome, WorkspaceProject } from "../types/api";

export interface ChooseProjectProps {
  place: Place;
  /** The workspace and its projects, null while it is being read. */
  workspace: WorkspaceHome | null;
  /** Open a project on the place. */
  onChoose: (project: WorkspaceProject) => void;
  /** Show the OS folder dialog and open the folder chosen. */
  onOpenFolder: () => void;
}

export function ChooseProject({ place, workspace, onChoose, onOpenFolder }: ChooseProjectProps) {
  const projects = workspace?.projects ?? [];
  const openFolder = (
    <Button size="sm" variant="outline" onClick={onOpenFolder}>
      <FolderOpen size={14} />
      Open a folder
    </Button>
  );
  return (
    <PageContainer width="narrow" data-slot="choose-project">
      <PageHeader
        title={placeLabel(place)}
        subtitle={t("Open a project first. This page is about one project at a time.")}
        actions={projects.length > 0 ? openFolder : undefined}
      />
      {!workspace ? (
        <LoadingFrame className="flex flex-col gap-2">
          {["w-32", "w-48", "w-40"].map((width) => (
            <ItemCard key={width}>
              <TextShape className={width} />
            </ItemCard>
          ))}
        </LoadingFrame>
      ) : projects.length === 0 ? (
        <EmptyState title={t("No projects yet")} action={openFolder} />
      ) : (
        <ul className="flex flex-col gap-2">
          {projects.map((p) => (
            <li key={p.key}>
              <ItemCard
                clickable
                data-testid={`choose-project-${p.key}`}
                onClick={() => onChoose(p)}
              >
                <span translate="no">{p.name || lastSegment(p.checkouts[0]?.path ?? p.key)}</span>
              </ItemCard>
            </li>
          ))}
        </ul>
      )}
    </PageContainer>
  );
}
