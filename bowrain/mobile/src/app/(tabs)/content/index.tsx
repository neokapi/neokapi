// The first screen of the Content tab, in two parts: Documents, the project's
// files, and Languages, the languages the person may review in it. Both show
// the project the person last opened, and the button at the top picks another.
// In a wide window this is the list beside the document (_layout.tsx), and
// the screen under the document opens on one of the project's documents.
import { Stack } from "expo-router";
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { DocumentList } from "../../../components/content/DocumentList";
import { NoDocument, OpeningDocument } from "../../../components/content/OpeningDocument";
import { LanguageList } from "../../../components/content/LanguageList";
import { useClosesWithProject, useListPane, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { PaneTitle } from "../../../components/SplitLayout";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["documents", "languages"] as const;

export default function Content() {
  const recent = useRecentProject();
  useClosesWithProject(recent);
  const [part, setPart] = usePart(PARTS, "documents");
  const wide = useWide();
  const list = useListPane() !== undefined;
  const title = list ? <PaneTitle>{t("Content")}</PaneTitle> : undefined;
  if (wide && !list) {
    return recent ? (
      <OpeningDocument key={`${recent.ws}/${recent.project}`} recent={recent} />
    ) : (
      <NoDocument />
    );
  }
  if (!recent) return <OpenProjectFirst header={title} />;
  const header = (
    <View className={title ? "gap-4 pb-4" : "gap-4 pt-2 pb-4"}>
      {title}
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
      {list ? null : <Stack.Screen options={{ title: t("Content"), headerRight: undefined }} />}
      {part === "documents" ? (
        <DocumentList key={`documents/${project}`} recent={recent} header={header} />
      ) : (
        <LanguageList key={`languages/${project}`} recent={recent} header={header} />
      )}
    </View>
  );
}
