import { useEffect } from "react";
import {
  Navigate,
  useNavigate,
  useRouteContext,
  type RouteComponent,
} from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import { Button, EmptyState, ItemCard, PageContainer, PageHeader, useApi } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { projectsQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";

/**
 * What a page about one project shows while every project is picked: the
 * projects, each opening the page on it. A workspace with one project opens on
 * that project.
 */
function ChooseProject({ title }: { title: string }) {
  const navigate = useNavigate();
  const api = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { data: projects } = useSuspenseQuery(projectsQueryOptions(api, activeWorkspace.slug));

  useEffect(() => {
    document.title = `${title} · ${activeWorkspace.name} · Bowrain`;
  }, [title, activeWorkspace.name]);

  if (projects.length === 1) {
    const [only] = projects;
    return (
      <Navigate
        to="."
        search={(prev: Record<string, unknown>) => ({
          ...prev,
          ...inProject(only.id, only.default_stream),
        })}
        replace
      />
    );
  }

  return (
    <PageContainer width="standard" data-testid="choose-project">
      <PageHeader title={title} />
      {projects.length === 0 ? (
        <EmptyState
          title={t("No projects yet")}
          action={
            <Button
              onClick={() =>
                void navigate({
                  to: "/$workspace",
                  params: { workspace: activeWorkspace.slug },
                })
              }
            >
              {t("Create a project")}
            </Button>
          }
        />
      ) : (
        <ul className="flex flex-col gap-2">
          {projects.map((p) => (
            <li key={p.id}>
              <ItemCard
                clickable
                data-testid={`choose-project-${p.id}`}
                onClick={() =>
                  void navigate({
                    to: ".",
                    search: (prev: Record<string, unknown>) => ({
                      ...prev,
                      ...inProject(p.id, p.default_stream),
                    }),
                  })
                }
              >
                <span translate="no">{p.name}</span>
              </ItemCard>
            </li>
          ))}
        </ul>
      )}
    </PageContainer>
  );
}

/** ChooseProject for the page `title` names. The name is read at each render. */
export function chooseProject(title: () => string): RouteComponent {
  return function ChooseForPage() {
    return <ChooseProject title={title()} />;
  };
}

/**
 * A page of a place, by what is picked: `One` for a project, `All` for every
 * project. `One` starts afresh when the picker moves to another project or
 * stream, so a selection never outlives the project it was made in.
 */
export function byProject(One: RouteComponent, All: RouteComponent): RouteComponent {
  const ByProject: RouteComponent = () => {
    const { projectId, stream } = useProjectScope();
    return projectId ? <One key={`${projectId}/${stream}`} /> : <All />;
  };
  // The router loads a route's code through `preload`, beside its data.
  ByProject.preload = async () => {
    await Promise.all([One.preload?.(), All.preload?.()]);
  };
  return ByProject;
}
