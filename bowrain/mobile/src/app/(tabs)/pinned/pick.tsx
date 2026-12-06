// The sheet that picks the project whose pinned collections the tab shows.
import { useTranslation } from "react-i18next";

import { ProjectPicker } from "../../../components/ProjectPicker";

export default function PickPinnedProject() {
  const { t } = useTranslation();
  return <ProjectPicker title={t("pinned.pickTitle")} />;
}
