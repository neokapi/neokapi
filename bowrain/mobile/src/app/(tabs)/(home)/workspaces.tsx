// The first screen of the Home tab, in two parts: Overview, what waits for the
// person and the workspaces they belong to, and Activity, how the project they
// last opened changed. A wide window shows both: Overview as the list, and
// Activity beside it until something is opened (_layout.tsx).
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { ProjectActivity } from "../../../components/feed/ProjectActivity";
import { Overview } from "../../../components/home/Overview";
import { useListPane, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { PaneTitle } from "../../../components/SplitLayout";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["overview", "activity"] as const;

export default function Home() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "overview");
  const wide = useWide();
  const list = useListPane() !== undefined;
  const switcher = wide ? (
    <View className="pt-2" />
  ) : (
    <View className="pt-2 pb-4">
      <PartSwitch
        testID="home-part"
        parts={[
          { key: "overview", label: t("Overview") },
          { key: "activity", label: t("Activity") },
        ]}
        value={part}
        onChange={setPart}
      />
    </View>
  );
  if (list) return <Overview header={<PaneTitle>{t("Home")}</PaneTitle>} />;
  if (!wide && part === "overview") return <Overview header={switcher} />;
  if (!recent) {
    return <OpenProjectFirst header={switcher} title={t("Choose a project to see its activity")} />;
  }
  const { ws, project } = recent;
  return (
    <View collapsable={false} className="bg-background flex-1">
      <ProjectActivity
        key={`${ws}/${project}`}
        ws={ws}
        project={project}
        header={
          <>
            {switcher}
            <ProjectButton recent={recent} />
          </>
        }
      />
    </View>
  );
}
