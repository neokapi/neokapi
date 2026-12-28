// The first screen of the Context tab, in two parts: Explore, the project's
// map, and Pinned, the team's pinned collections. Both show the project the
// person last opened, and the button at the top picks another. In a wide window
// this is the list beside the page of what is opened from it (_layout.tsx),
// and the screen under that page opens on the page the person opened the last
// time.
import { Stack } from "expo-router";
import { useEffect } from "react";
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { ProjectMap } from "../../../components/explore/ProjectMap";
import { PinnedCollections } from "../../../components/explore/PinnedCollections";
import { useClosesWithProject, useListPane, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { NothingOpen, PaneTitle } from "../../../components/SplitLayout";
import { forgetPlace, lastOpened, setOpensOn, useOpensOn } from "../../../lib/lastOpened";
import { useOpened, usePart } from "../../../lib/parts";
import { useRecentProject, type RecentProject } from "../../../lib/recentProject";
import { NodePage } from "./explore/[ws]/[project]/node";

const PARTS = ["explore", "pinned"] as const;

/**
 * The right side before the person opens something from the map: the page they
 * opened the last time in this project. It is read once, so Back from the first
 * page they open leads here and not to that page again.
 */
function OpeningPage({ recent }: { recent: RecentProject }) {
  const { ws, project } = recent;
  const opened = useOpened();
  const place = useOpensOn("context", recent);
  useEffect(() => {
    const last = lastOpened("context", { ws, project });
    if (last && !place) setOpensOn("context", last);
  }, [place, ws, project]);
  if (!place) return <NoPage />;
  if (!opened) return null;
  return (
    <NodePage ws={ws} project={project} at={place.ref} label={place.label} onAbsent={forgetPage} />
  );
}

const forgetPage = () => forgetPlace("context");

function NoPage() {
  return (
    <>
      <Stack.Screen options={{ title: "", headerRight: undefined }} />
      <NothingOpen icon="map-outline" title={t("Choose something from the map to see it here")} />
    </>
  );
}

export default function Context() {
  const recent = useRecentProject();
  useClosesWithProject(recent);
  const [part, setPart] = usePart(PARTS, "explore");
  const wide = useWide();
  const list = useListPane() !== undefined;
  const title = list ? <PaneTitle>{t("Context")}</PaneTitle> : undefined;
  if (wide && !list) {
    return recent ? (
      <OpeningPage key={`${recent.ws}/${recent.project}`} recent={recent} />
    ) : (
      <NoPage />
    );
  }
  if (!recent) return <OpenProjectFirst header={title} />;
  const header = (
    <View className={title ? "gap-4" : "gap-4 pt-2"}>
      {title}
      <ProjectButton recent={recent} />
      <PartSwitch
        testID="context-part"
        parts={[
          { key: "explore", label: t("Explore") },
          { key: "pinned", label: t("Pinned") },
        ]}
        value={part}
        onChange={setPart}
      />
    </View>
  );
  const project = `${recent.ws}/${recent.project}`;
  return (
    <View collapsable={false} className="bg-background flex-1">
      {list ? null : <Stack.Screen options={{ title: t("Context"), headerRight: undefined }} />}
      {part === "explore" ? (
        <ProjectMap key={`explore/${project}`} recent={recent} header={header} />
      ) : (
        <PinnedCollections key={`pinned/${project}`} recent={recent} header={header} />
      )}
    </View>
  );
}
