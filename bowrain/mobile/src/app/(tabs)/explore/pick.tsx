// The sheet that picks the project Explore maps.
import { useTranslation } from "react-i18next";

import { ProjectPicker } from "../../../components/ProjectPicker";

export default function PickExploreProject() {
  const { t } = useTranslation();
  return <ProjectPicker title={t("explore.pickTitle")} />;
}
