import { Button, Card, EmptyState, When } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useLocales } from "../hooks/useLocales";
import type { ArchivedProject } from "../types/api";
import { SettingsRowsShape } from "./skeletons";

export interface ArchivedProjectsViewProps {
  projects: ArchivedProject[];
  loading?: boolean;
  onRestoreProject: (id: string) => void;
  onPermanentlyDelete: (id: string) => void;
}

/**
 * The projects taken out of use. The server keeps each one until somebody
 * deletes it here.
 */
export function ArchivedProjectsView({
  projects,
  loading,
  onRestoreProject,
  onPermanentlyDelete,
}: ArchivedProjectsViewProps) {
  const { getDisplayName } = useLocales();
  if (loading && projects.length === 0) return <SettingsRowsShape rows={1} />;
  if (projects.length === 0) return <EmptyState title={t("No archived projects")} />;
  return (
    <Card className="overflow-hidden p-0">
      <ul className="divide-y divide-border/50">
        {projects.map((project) => (
          <li
            key={project.id}
            className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3"
            data-testid={`archived-${project.id}`}
          >
            <div className="min-w-0 flex-1 basis-48">
              <div className="truncate text-sm font-medium" translate="no">
                {project.name}
              </div>
              <div className="text-xs text-muted-foreground">
                {[project.default_source_language, ...project.target_languages]
                  .map(getDisplayName)
                  .join(", ")}
                {" · "}
                <When iso={project.archived_at} relative />
              </div>
            </div>
            <div className="flex items-center gap-4">
              <Button
                variant="ghost"
                size="sm"
                className="text-destructive hover:text-destructive"
                onClick={() => onPermanentlyDelete(project.id)}
              >
                Delete
              </Button>
              <Button variant="outline" size="sm" onClick={() => onRestoreProject(project.id)}>
                Restore
              </Button>
            </div>
          </li>
        ))}
      </ul>
    </Card>
  );
}
