// The first screen of the Context tab, in two parts: Explore, the project's
// map, and Pinned, the team's pinned collections. Both show the project the
// person last opened, and the button at the top picks another. In a wide window
// this is the list beside the page of what is opened from it (_layout.tsx).
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { ProjectMap } from "../../../components/explore/ProjectMap";
import { PinnedCollections } from "../../../components/explore/PinnedCollections";
import { useListPane, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { NothingOpen, PaneTitle } from "../../../components/SplitLayout";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["explore", "pinned"] as const;

export default function Context() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "explore");
  const wide = useWide();
  const list = useListPane() !== undefined;
  const title = list ? <PaneTitle>{t("Context")}</PaneTitle> : undefined;
  if (wide && !list) {
    return (
      <NothingOpen icon="map-outline" title={t("Choose something from the map to see it here")} />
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
      {part === "explore" ? (
        <ProjectMap key={`explore/${project}`} recent={recent} header={header} />
      ) : (
        <PinnedCollections key={`pinned/${project}`} recent={recent} header={header} />
      )}
    </View>
  );
}
