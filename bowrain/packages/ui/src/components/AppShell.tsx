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
import { AppSidebar, type AppSidebarProps } from "./AppSidebar";
import { placeItem } from "./places";
import {
  BreadcrumbProvider,
  useBreadcrumb,
  type BreadcrumbItem,
} from "../context/BreadcrumbContext";
import { BreadcrumbBar } from "./BreadcrumbBar";

export interface AppShellProps extends AppSidebarProps {
  /** The page inside the place. */
  tab?: string;
  /** The name of the picked project. */
  projectName?: string;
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
  /** A strip under the top bar, on every page. It takes its own height, so it
   * covers no part of the page. */
  noticeSlot?: ReactNode;
  children: ReactNode;
  contentClassName?: string;
}

function Header({ pickerSlot, headerSlot }: Pick<AppShellProps, "pickerSlot" | "headerSlot">) {
  const breadcrumbs = useBreadcrumb();
  const { isMobile } = useSidebar();

  return (
    // It names the project and the document, which a session recording masks.
    <header data-sensitive="" className="flex h-12 shrink-0 items-center gap-2">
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
  noticeSlot,
  children,
  contentClassName,
  tab,
  projectName,
  ...sidebar
}: AppShellProps) {
  const { place, onOpen } = sidebar;
  const item = place ? placeItem(place) : undefined;
  const shared = item?.tabs.find((i) => i.id === tab)?.shared;

  return (
    <SidebarProvider>
      <BreadcrumbProvider base={breadcrumbs}>
        <AppSidebar {...sidebar} />
        <SidebarInset>
          <Header pickerSlot={pickerSlot} headerSlot={headerSlot} />
          {noticeSlot}
          {/* A place with one page has nothing to choose between. */}
          {item && item.tabs.length > 1 && (
            <PlaceTabs
              label={item.label}
              tabs={item.tabs}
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
            {/* The scroll container is positioned, so an absolutely positioned
                descendant (every `sr-only` label is one) is laid out inside it
                and scrolls with the page. Without it such an element anchors
                to <main>, which clips, and adds height there that no scrollbar
                reaches. */}
            <div
              // Every page is content: a session recording shows how it is laid
              // out and masks its words.
              data-sensitive=""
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
