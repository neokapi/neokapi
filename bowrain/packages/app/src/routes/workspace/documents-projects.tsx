// Content while every project is picked: the projects, each opening the list of
// its documents.

import { useEffect } from "react";
import { Link, Navigate, useRouteContext } from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import { useApi } from "@neokapi/ui";
import {
  PageContainer,
  PageHeader,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { projectsQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { inProject } from "../project-scope";
import { NoProjects } from "./choose-project";

export function DocumentsOfProjects() {
  const api = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { data: projects } = useSuspenseQuery(projectsQueryOptions(api, activeWorkspace.slug));
  useEffect(() => {
    document.title = `${t("Documents")} · ${activeWorkspace.name} · Bowrain`;
  }, [activeWorkspace.name]);

  // The list keeps what it is narrowed to, and a collection is of one project.
  const pick = (p: (typeof projects)[number]) => ({
    to: "/$workspace/content" as const,
    params: { workspace: activeWorkspace.slug },
    search: (prev: Record<string, unknown>) => ({
      ...prev,
      collection: undefined,
      ...inProject(p.id, p.default_stream),
    }),
  });

  if (projects.length === 1) return <Navigate {...pick(projects[0])} replace />;
  return (
    <PageContainer width="wide" data-testid="choose-project">
      <PageHeader
        className="mb-4"
        title={t("Documents")}
        subtitle={
          projects.length > 0 && (
            <span className="tabular-nums">
              {t("{count, plural, one {# project} other {# projects}}", {
                count: projects.length,
              })}
            </span>
          )
        }
      />
      {projects.length === 0 ? (
        <NoProjects workspace={activeWorkspace.slug} />
      ) : (
        <Table aria-label={t("Projects")}>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="w-full pl-0">{t("Project")}</TableHead>
              <TableHead className="text-right">{t("Documents")}</TableHead>
              <TableHead className="text-right max-sm:hidden">{t("Words")}</TableHead>
              <TableHead className="text-right max-sm:hidden">{t("Languages")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {projects.map((p) => (
              <TableRow key={p.id} className="tabular-nums">
                <TableCell className="h-11 max-w-0 py-1 pl-0">
                  <Link
                    {...pick(p)}
                    data-testid={`choose-project-${p.id}`}
                    translate="no"
                    className="block truncate rounded-sm hover:underline focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                  >
                    {p.name}
                  </Link>
                </TableCell>
                <TableCell className="py-1 text-right">{number(p.item_count ?? 0)}</TableCell>
                <TableCell className="py-1 text-right text-muted-foreground max-sm:hidden">
                  {number(p.word_count ?? 0)}
                </TableCell>
                <TableCell className="py-1 text-right text-muted-foreground max-sm:hidden">
                  {number(p.target_languages.length)}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </PageContainer>
  );
}

const number = (count: number) =>
  t("{count, number}", "how many documents, words or languages a project has", { count });
