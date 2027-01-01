import {
  NavCount,
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { Workspace } from "../types/api";
import { WorkspaceSwitcher } from "./WorkspaceSwitcher";
import { MobileWorkspaceSwitcher } from "./MobileWorkspaceSwitcher";
import { places, type Place, type PlaceItem } from "./places";

export interface AppSidebarProps {
  workspaces: Workspace[];
  activeWorkspace: Workspace | null;
  onSelectWorkspace: (ws: Workspace) => void;
  onCreateWorkspace?: () => void;
  /** The place the page belongs to. Absent on the account page. */
  place?: Place;
  /** Open a place on its first page, or on the page named. */
  onOpen: (place: Place, tab?: string) => void;
  /** What waits in a place. A place with nothing waiting draws no number. */
  counts?: Partial<Record<Place, number>>;
}

function PlaceButton({
  item,
  active,
  onOpen,
  labelled,
  count = 0,
}: {
  item: PlaceItem;
  active: boolean;
  onOpen: () => void;
  count?: number;
  /** The rail draws the name under the icon, the drawer beside it. */
  labelled: "under" | "beside";
}) {
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        isActive={active}
        aria-current={active ? "page" : undefined}
        onClick={onOpen}
        data-testid={`nav-${item.id}`}
        className={
          labelled === "under"
            ? "relative h-auto flex-col justify-center gap-1 px-1 py-2 [&_svg]:size-5"
            : undefined
        }
      >
        {item.icon}
        <span
          translate="no"
          className={labelled === "under" ? "w-full truncate text-center text-[11px]" : undefined}
        >
          {item.label}
        </span>
        {count > 0 && (
          <span
            data-testid={`count-${item.id}`}
            className={
              labelled === "under" ? "absolute top-0.5 left-1/2 ml-1.5 leading-none" : "ml-auto"
            }
          >
            <span className="sr-only">{t("{count} waiting", { count })}</span>
            <span aria-hidden>
              <NavCount
                count={count}
                className={
                  labelled === "under"
                    ? "inline-block bg-primary px-1 text-[10px] text-primary-foreground"
                    : undefined
                }
              />
            </span>
          </span>
        )}
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

/** The five entries. Settings sits apart, at the foot of the rail. */
function PlaceNav({
  place,
  onOpen,
  counts,
  labelled,
}: Pick<AppSidebarProps, "place" | "onOpen" | "counts"> & { labelled: "under" | "beside" }) {
  const items = places();
  const group = (of: PlaceItem[], className?: string) => (
    <SidebarGroup className={className}>
      <SidebarGroupContent>
        <SidebarMenu className="gap-1">
          {of.map((item) => (
            <PlaceButton
              key={item.id}
              item={item}
              active={place === item.id}
              onOpen={() => onOpen(item.id)}
              labelled={labelled}
              count={counts?.[item.id]}
            />
          ))}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  );
  return (
    <>
      {group(items.filter((i) => i.id !== "settings"))}
      {group(
        items.filter((i) => i.id === "settings"),
        labelled === "under" ? "mt-auto" : undefined,
      )}
    </>
  );
}

/** The rail with the places, or a drawer with them on a narrow screen. */
export function AppSidebar({
  workspaces,
  activeWorkspace,
  onSelectWorkspace,
  onCreateWorkspace,
  place,
  onOpen,
  counts,
}: AppSidebarProps) {
  const { isMobile, setOpenMobile } = useSidebar();

  if (isMobile) {
    const open = (to: Place) => {
      onOpen(to);
      setOpenMobile(false);
    };
    return (
      <Sidebar collapsible="offcanvas">
        <SidebarHeader>
          <MobileWorkspaceSwitcher
            workspaces={workspaces}
            activeWorkspace={activeWorkspace}
            onSelectWorkspace={onSelectWorkspace}
            onCreateWorkspace={onCreateWorkspace}
            onOpenBilling={activeWorkspace ? () => onOpen("settings", "billing") : undefined}
          />
        </SidebarHeader>
        <SidebarContent>
          <PlaceNav place={place} onOpen={open} counts={counts} labelled="beside" />
        </SidebarContent>
      </Sidebar>
    );
  }

  return (
    <Sidebar collapsible="none" className="!w-19">
      {/* The top inset clears the macOS window buttons in the desktop shell,
          which sets html.bw-desktop-mac. */}
      <SidebarHeader data-sensitive="" className="[html.bw-desktop-mac_&]:mt-9">
        <WorkspaceSwitcher
          workspaces={workspaces}
          activeWorkspace={activeWorkspace}
          onSelectWorkspace={onSelectWorkspace}
          onCreateWorkspace={onCreateWorkspace}
          onOpenBilling={activeWorkspace ? () => onOpen("settings", "billing") : undefined}
        />
      </SidebarHeader>
      <SidebarContent className="[&_svg]:stroke-[1.5]">
        <PlaceNav place={place} onOpen={onOpen} counts={counts} labelled="under" />
      </SidebarContent>
    </Sidebar>
  );
}
