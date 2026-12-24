// The first screen of the Content tab, in two parts: Documents, the project's
// files, and Languages, the languages the person may review in it. Both show
// the project the person last opened, and the button at the top picks another.
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { DocumentList } from "../../../components/content/DocumentList";
import { LanguageList } from "../../../components/content/LanguageList";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["documents", "languages"] as const;

export default function Content() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "documents");
  if (!recent) return <OpenProjectFirst />;
  const header = (
    <View className="gap-4 pt-2 pb-4">
      <ProjectButton recent={recent} />
      <PartSwitch
        testID="content-part"
        parts={[
          { key: "documents", label: t("Documents") },
          { key: "languages", label: t("Languages") },
        ]}
        value={part}
        onChange={setPart}
      />
    </View>
  );
  const project = `${recent.ws}/${recent.project}`;
  return (
    <View collapsable={false} className="bg-background flex-1">
      {part === "documents" ? (
        <DocumentList key={`documents/${project}`} recent={recent} header={header} />
      ) : (
        <LanguageList key={`languages/${project}`} recent={recent} header={header} />
      )}
    </View>
  );
}
