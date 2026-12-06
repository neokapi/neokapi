// The sheet that picks the Activity tab's project.
import { useTranslation } from "react-i18next";

import { ProjectPicker } from "../../../components/ProjectPicker";

export default function PickProject() {
  const { t } = useTranslation();
  return <ProjectPicker title={t("activity.pickTitle")} />;
}
