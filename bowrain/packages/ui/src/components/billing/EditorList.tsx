import { t } from "@neokapi/i18n-react/runtime";
import type { EditorSeats, WorkspaceEditor } from "@neokapi/bowrain-client";
import { ActorMark, Badge } from "@neokapi/ui-primitives";

/**
 * The editors of a workspace by name, each with the role that makes them one. On a
 * plan with one editor, that is the owner. The rights of the others are stored, and
 * work again on another plan. In a workspace that accepts no changes, nobody's rights
 * have an effect, so none is marked.
 */
export function EditorList({
  seats,
  readOnly = false,
}: {
  seats: EditorSeats;
  readOnly?: boolean;
}) {
  const paused = (editor: WorkspaceEditor) =>
    !readOnly && seats.limit === 1 && editor.role !== "owner";
  return (
    <ul className="divide-y divide-border/50" data-testid="editor-list">
      {seats.editors.map((editor) => (
        <li key={editor.userId} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5">
          <span className="flex min-w-0 flex-1 basis-40 items-center gap-3">
            <ActorMark actor="person" name={editor.name} size="sm" decorative />
            <span className="truncate text-sm" translate="no">
              {editor.name}
            </span>
          </span>
          <span className="flex min-w-0 flex-wrap items-center gap-2 text-sm text-muted-foreground">
            {reasonsOf(editor).join(" · ")}
            {paused(editor) && <Badge variant="outline">{t("No effect on this plan")}</Badge>}
          </span>
        </li>
      ))}
    </ul>
  );
}

/** The roles that make a person an editor. */
function reasonsOf(editor: WorkspaceEditor): string[] {
  switch (editor.role) {
    case undefined:
      break;
    case "owner":
      return [t("Owner")];
    case "admin":
      return [t("Workspace admin")];
    default:
      return [t("The workspace role {role}", { role: editor.role })];
  }
  // A project that the reader may not open has no name here.
  if (editor.projects.length === 0) return [t("A role in a project you cannot open")];
  return editor.projects.map(({ role, projectName: project, team }) =>
    team
      ? t("{role} in {project}, from the team {team}", { role, project, team })
      : t("{role} in {project}", { role, project }),
  );
}
