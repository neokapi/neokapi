import {
  Badge,
  PlaceTabs,
  Separator,
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
  cn,
  useSidebar,
} from "@neokapi/ui-primitives";
import type { ReactNode } from "react";
import { AppSidebar, SettingsNav, type AppSidebarProps } from "./AppSidebar";
import { placeItem } from "./places";
import {
  BreadcrumbProvider,
  useBreadcrumb,
  type BreadcrumbItem,
} from "../context/BreadcrumbContext";
import { BreadcrumbBar } from "./BreadcrumbBar";

export interface AppShellProps extends AppSidebarProps {
  /** The project picker, and what belongs beside it, at the start of the top bar. */
  pickerSlot?: ReactNode;
  /**
   * The trail the shell derives from the URL. A mounted route appends what only
   * it can name (a collection's title, a file) with useBreadcrumbExtra. The
   * header draws it once it leads somewhere below the page's tab.
   */
  breadcrumbs?: BreadcrumbItem[];
  /** The controls at the end of the top bar. */
  headerSlot?: ReactNode;
  children: ReactNode;
  contentClassName?: string;
}

function Header({ pickerSlot, headerSlot }: Pick<AppShellProps, "pickerSlot" | "headerSlot">) {
  const breadcrumbs = useBreadcrumb();
  const { isMobile } = useSidebar();

  return (
    <header className="flex h-12 shrink-0 items-center gap-2">
      <div className="flex min-w-0 flex-1 items-center gap-2 px-4">
        {isMobile && (
          <>
            <SidebarTrigger className="-ml-1" />
            <Separator orientation="vertical" className="mr-1 data-[orientation=vertical]:h-4" />
          </>
        )}
        {pickerSlot}
        {/* One step is the tab, which the row below already marks. On a narrow
            screen the lit tab is the way back up. */}
        {breadcrumbs.length > 1 && (
          <BreadcrumbBar items={breadcrumbs} className="ml-2 hidden md:block" />
        )}
      </div>
      {headerSlot && <div className="flex shrink-0 items-center gap-1 px-4">{headerSlot}</div>}
    </header>
  );
}

/** The app around a page: the places, the project picker, and the page's tabs. */
export function AppShell({
  pickerSlot,
  breadcrumbs,
  headerSlot,
  children,
  contentClassName,
  ...sidebar
}: AppShellProps) {
  const { place, tab, onOpen, counts, activeWorkspace, projectName } = sidebar;
  const item = place ? placeItem(place) : undefined;
  const shared = item?.tabs.find((i) => i.id === tab)?.shared;

  return (
    <SidebarProvider>
      <BreadcrumbProvider base={breadcrumbs}>
        <AppSidebar {...sidebar} />
        <SidebarInset>
          <Header pickerSlot={pickerSlot} headerSlot={headerSlot} />
          {item && item.tabs.length > 0 && (
            <PlaceTabs
              label={item.label}
              tabs={item.tabs.map(({ id, label }) => ({
                id,
                label,
                count: counts?.[`${item.id}/${id}`],
              }))}
              active={tab}
              onSelect={(id) => onOpen(item.id, id)}
              // The picker stands on one project and this page shows all of
              // them, so the page says so.
              trailing={
                shared && projectName ? (
                  <Badge variant="secondary" data-testid="shared-page">
                    Shared by all projects
                  </Badge>
                ) : undefined
              }
            />
          )}
          <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
            {place === "settings" && (
              <nav
                aria-label={item?.label}
                data-settings-nav=""
                className="hidden w-52 shrink-0 flex-col overflow-y-auto border-r bg-sidebar text-sidebar-foreground md:flex"
              >
                <SettingsNav
                  workspaceName={activeWorkspace?.name ?? ""}
                  projectName={projectName}
                  tab={tab}
                  onOpen={(page) => onOpen("settings", page)}
                  counts={counts}
                />
              </nav>
            )}
            {/* The scroll container is positioned, so an absolutely positioned
                descendant (every `sr-only` label is one) is laid out inside it
                and scrolls with the page. Without it such an element anchors
                to <main>, which clips, and adds height there that no scrollbar
                reaches. */}
            <div
              className={cn(
                "relative flex min-h-0 min-w-0 flex-1 flex-col overflow-auto",
                contentClassName,
              )}
            >
              {children}
            </div>
          </div>
        </SidebarInset>
      </BreadcrumbProvider>
    </SidebarProvider>
  );
}
