// The first screen of the Context tab, in two parts: Explore, the project's
// map, and Pinned, the team's pinned collections. Both show the project the
// person last opened, and the button at the top picks another.
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { ProjectMap } from "../../../components/explore/ProjectMap";
import { PinnedCollections } from "../../../components/explore/PinnedCollections";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["explore", "pinned"] as const;

export default function Context() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "explore");
  if (!recent) return <OpenProjectFirst />;
  const header = (
    <View className="gap-4 pt-2">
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
