import {
  NavCount,
  Sidebar,
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarSeparator,
  useSidebar,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { Workspace } from "../types/api";
import { WorkspaceSwitcher } from "./WorkspaceSwitcher";
import { MobileWorkspaceSwitcher } from "./MobileWorkspaceSwitcher";
import { places, settingsSections, type Place, type PlaceItem } from "./places";

export interface AppSidebarProps {
  workspaces: Workspace[];
  activeWorkspace: Workspace | null;
  onSelectWorkspace: (ws: Workspace) => void;
  onCreateWorkspace?: () => void;
  /** The place the page belongs to. Absent on the account page. */
  place?: Place;
  /** The page inside the place: a tab, or a page of Settings. */
  tab?: string;
  /** Open a place on its first page, or on the page named. */
  onOpen: (place: Place, tab?: string) => void;
  /** Items waiting behind a page, keyed `place/tab`. */
  counts?: Record<string, number>;
  /** The name of the picked project, over its pages in Settings. */
  projectName?: string;
}

function PlaceButton({
  item,
  active,
  onOpen,
  labelled,
}: {
  item: PlaceItem;
  active: boolean;
  onOpen: () => void;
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
            ? "h-auto flex-col justify-center gap-1 px-1 py-2 [&_svg]:size-5"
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
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

/** The five entries. Settings sits apart, at the foot of the rail. */
function PlaceNav({
  place,
  onOpen,
  labelled,
}: Pick<AppSidebarProps, "place" | "onOpen"> & { labelled: "under" | "beside" }) {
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

/**
 * The pages of Settings: the workspace's, then the picked project's under its
 * name. The panel beside the rail and the drawer on a narrow screen draw the
 * same list.
 */
export function SettingsNav({
  workspaceName,
  projectName,
  tab,
  onOpen,
  counts,
}: {
  workspaceName: string;
  projectName?: string;
  tab?: string;
  onOpen: (tab: string) => void;
  counts?: Record<string, number>;
}) {
  return (
    <>
      {settingsSections().map((section) => (
        <SidebarGroup key={section.scope}>
          <SidebarGroupLabel translate="no">
            {section.scope === "workspace" ? workspaceName : (projectName ?? t("Project"))}
          </SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {section.items.map((item) => (
                <SidebarMenuItem key={item.id}>
                  <SidebarMenuButton
                    isActive={tab === item.id}
                    aria-current={tab === item.id ? "page" : undefined}
                    onClick={() => onOpen(item.id)}
                    data-testid={`tab-${item.id}`}
                  >
                    {item.icon}
                    <span translate="no">{item.label}</span>
                    <NavCount count={counts?.[`settings/${item.id}`]} className="ml-auto" />
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      ))}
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
  tab,
  onOpen,
  counts,
  projectName,
}: AppSidebarProps) {
  const { isMobile, setOpenMobile } = useSidebar();

  if (isMobile) {
    const open = (to: Place, page?: string) => {
      onOpen(to, page);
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
          />
        </SidebarHeader>
        <SidebarContent>
          <PlaceNav place={place} onOpen={open} labelled="beside" />
          {place === "settings" && (
            <>
              <SidebarSeparator />
              <SettingsNav
                workspaceName={activeWorkspace?.name ?? ""}
                projectName={projectName}
                tab={tab}
                onOpen={(page) => open("settings", page)}
                counts={counts}
              />
            </>
          )}
        </SidebarContent>
      </Sidebar>
    );
  }

  return (
    <Sidebar collapsible="none" className="!w-19">
      {/* The top inset clears the macOS window buttons in the desktop shell,
          which sets html.bw-desktop-mac. */}
      <SidebarHeader className="[html.bw-desktop-mac_&]:mt-9">
        <WorkspaceSwitcher
          workspaces={workspaces}
          activeWorkspace={activeWorkspace}
          onSelectWorkspace={onSelectWorkspace}
          onCreateWorkspace={onCreateWorkspace}
        />
      </SidebarHeader>
      <SidebarContent className="[&_svg]:stroke-[1.5]">
        <PlaceNav place={place} onOpen={onOpen} labelled="under" />
      </SidebarContent>
    </Sidebar>
  );
}
