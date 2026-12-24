import { useNavigate, useParams } from "@tanstack/react-router";
import { EditorSurfaceTabs, type EditorSurface, useStream } from "@neokapi/ui";
import { inProject } from "../project-scope";

/**
 * The switcher over a document's surfaces, for the routes that edit it. Review
 * is the queue, narrowed to the document.
 */
export function useEditorSurfaceNav(active: EditorSurface): React.ReactNode {
  const navigate = useNavigate();
  const { workspace, projectId, _splat } = useParams({ strict: false });
  const { activeStream } = useStream();

  const go = (surface: EditorSurface) => {
    if (surface === active || !projectId || !_splat) return;
    if (surface === "review") {
      void navigate({
        to: "/$workspace/review",
        params: { workspace: workspace ?? "" },
        search: { ...inProject(projectId, activeStream), document: _splat },
      });
      return;
    }
    const path =
      surface === "translate"
        ? "/$workspace/p/$projectId/s/$stream/translate/$"
        : "/$workspace/p/$projectId/s/$stream/pre-process/$";
    void navigate({
      to: path,
      params: {
        workspace: workspace ?? "",
        projectId,
        stream: activeStream,
        _splat,
      },
    });
  };

  return <EditorSurfaceTabs active={active} onSelect={go} />;
}
