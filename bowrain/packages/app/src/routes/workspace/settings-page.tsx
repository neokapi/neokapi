import { useEffect, type ReactNode } from "react";
import { useNavigate, useRouteContext } from "@tanstack/react-router";
import { Button, PageContainer, PageHeader, useBreadcrumbExtra, type PageWidth } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { WorkspaceRouteContext } from "..";
import { allProjects } from "../project-scope";

/**
 * The title of a page of Settings, for the heading and the browser tab. Settings
 * follow the project picker, so the title starts with whose settings the page
 * shows: the project's name when one is given, the workspace's name otherwise.
 */
export function useSettingsTitle(page: string, projectName?: string): string {
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const title = `${projectName ?? activeWorkspace.name} · ${page}`;
  useEffect(() => {
    document.title = `${title} · Bowrain`;
  }, [title]);
  return title;
}

/**
 * Leaves the picked project for the workspace's settings: the same page of
 * them, or General from a page the workspace has none of its own for.
 */
export function WorkspaceSettingsButton({ toGeneral = false }: { toGeneral?: boolean }) {
  const navigate = useNavigate();
  return (
    <Button
      variant="outline"
      size="sm"
      data-testid="workspace-settings"
      onClick={() =>
        void navigate({
          to: toGeneral ? "/$workspace/settings" : ".",
          search: (prev: Record<string, unknown>) => ({ ...prev, ...allProjects }),
        })
      }
    >
      {t("Workspace settings")}
    </Button>
  );
}

/** A page of Settings: the heading that names the owner, and its sections. */
export function SettingsPage({
  page,
  projectName,
  projectOnly = false,
  width = "standard",
  children,
}: {
  page: string;
  projectName?: string;
  /** Whether each project has this page and the workspace has none. */
  projectOnly?: boolean;
  width?: PageWidth;
  children: ReactNode;
}) {
  const title = useSettingsTitle(page, projectName);
  return (
    <PageContainer width={width} data-testid="settings-heading">
      <PageHeader
        title={title}
        actions={projectName && <WorkspaceSettingsButton toGeneral={projectOnly} />}
      />
      <div className="flex flex-col gap-8">{children}</div>
    </PageContainer>
  );
}

/** Adds a page below a tab of Settings to the trail in the top bar. */
export function useSettingsTrail(page: string) {
  useBreadcrumbExtra([{ label: page }]);
}

/** One line that opens a page below the tab, or a dialog. */
export function SettingsLink({
  label,
  action,
  destructive,
  onOpen,
}: {
  label: string;
  /** What the button does, such as "Edit roles". */
  action: string;
  destructive?: boolean;
  onOpen: () => void;
}) {
  return (
    <div className="flex items-center justify-between gap-4 py-2.5">
      <span className="text-sm font-medium">{label}</span>
      <Button variant={destructive ? "destructive" : "outline"} size="sm" onClick={onOpen}>
        {action}
      </Button>
    </div>
  );
}
