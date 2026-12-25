import { CircleHelp, Compass, FileText, Home, ListChecks, Settings } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { cn, useOptionalGuide } from "@neokapi/ui-primitives";
import { PLACES, placeLabel, type Place } from "../lib/places";

const SW = 1.5;

/** The same icons the Bowrain web app gives its places. */
const ICONS: Record<Place, typeof Home> = {
  home: Home,
  review: ListChecks,
  content: FileText,
  context: Compass,
  settings: Settings,
};

interface IconSidebarProps {
  /** The place the page on view belongs to. */
  place: Place;
  /** Open a place on its first page. */
  onOpen: (place: Place) => void;
}

/** The rail: the places, then Help and Settings at its foot. */
export function IconSidebar({ place, onOpen }: IconSidebarProps) {
  const guide = useOptionalGuide();
  const entry = (id: Place) => {
    const Icon = ICONS[id];
    return (
      <RailButton
        key={id}
        data-slot="sidebar-item"
        data-view={id}
        label={placeLabel(id)}
        icon={<Icon size={20} strokeWidth={SW} />}
        active={place === id}
        onClick={() => onOpen(id)}
      />
    );
  };
  return (
    <aside className="flex h-full w-16 flex-col items-center px-1 py-2">
      <nav aria-label={t("Places")} className="flex w-full flex-1 flex-col gap-1">
        {PLACES.filter((id) => id !== "settings").map(entry)}
        <div className="mt-auto flex flex-col gap-1">
          {guide && (
            <RailButton
              data-slot="sidebar-help"
              label={t("Help")}
              icon={<CircleHelp size={20} strokeWidth={SW} />}
              onClick={() => guide.openHelp()}
            />
          )}
          {entry("settings")}
        </div>
      </nav>
    </aside>
  );
}

/** One entry of the rail: an icon with its name under it. */
function RailButton({
  label,
  icon,
  active,
  onClick,
  ...data
}: {
  "data-slot": string;
  "data-view"?: Place;
  label: string;
  icon: React.ReactNode;
  active?: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      translate="no"
      {...data}
      aria-current={active ? "page" : undefined}
      onClick={onClick}
      className={cn(
        "flex w-full cursor-pointer flex-col items-center gap-0.5 rounded-lg px-0.5 py-1.5 text-[11px] leading-tight transition-colors",
        active
          ? "bg-primary text-primary-foreground"
          : "text-muted-foreground hover:bg-accent hover:text-foreground",
      )}
    >
      {icon}
      <span className="w-full truncate text-center">{label}</span>
    </button>
  );
}
