// The first screen of the Home tab, in two parts: Overview, what waits for the
// person and the workspaces they belong to, and Activity, how the project they
// last opened changed.
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { ProjectActivity } from "../../../components/feed/ProjectActivity";
import { Overview } from "../../../components/home/Overview";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["overview", "activity"] as const;

export default function Home() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "overview");
  const switcher = (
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
  if (part === "overview") return <Overview header={switcher} />;
  if (!recent) return <OpenProjectFirst header={switcher} />;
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
