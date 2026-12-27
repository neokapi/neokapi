// The first screen of the Content tab, in two parts: Documents, the project's
// files, and Languages, the languages the person may review in it. Both show
// the project the person last opened, and the button at the top picks another.
// In a wide window this is the list beside the document (_layout.tsx).
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { DocumentList } from "../../../components/content/DocumentList";
import { LanguageList } from "../../../components/content/LanguageList";
import { useListPane, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { OpenProjectFirst, ProjectButton } from "../../../components/ProjectPicker";
import { NothingOpen, PaneTitle } from "../../../components/SplitLayout";
import { usePart } from "../../../lib/parts";
import { useRecentProject } from "../../../lib/recentProject";

const PARTS = ["documents", "languages"] as const;

export default function Content() {
  const recent = useRecentProject();
  const [part, setPart] = usePart(PARTS, "documents");
  const wide = useWide();
  const list = useListPane() !== undefined;
  const title = list ? <PaneTitle>{t("Content")}</PaneTitle> : undefined;
  if (wide && !list) {
    return (
      <NothingOpen icon="document-text-outline" title={t("Choose a document to read it here")} />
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
      {part === "documents" ? (
        <DocumentList key={`documents/${project}`} recent={recent} header={header} />
      ) : (
        <LanguageList key={`languages/${project}`} recent={recent} header={header} />
      )}
    </View>
  );
}
