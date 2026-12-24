import type { ReactNode } from "react";
import Link from "@docusaurus/Link";
import { translate } from "@docusaurus/Translate";
import { usePluginData } from "@docusaurus/useGlobalData";
import { LEVELS, LEVEL_NAME } from "../../pages/format-maturity/_types";
import { FAMILY_IDS, type FamilyId, type FrontPageData } from "./formatFamilies";
import styles from "./FormatSupport.module.css";

// Every format kapi reads, by family, with the level the format maturity
// dataset gives it. web/plugins/front-page.mjs picks these fields from
// the generated reference when the site is built.

const LABELS: Record<FamilyId, string> = {
  "office-doc": translate({ id: "home.formats.office", message: "Office files" }),
  "rich-markup": translate({ id: "home.formats.markup", message: "Pages and documents" }),
  "catalog-keyvalue": translate({ id: "home.formats.catalogs", message: "App strings" }),
  "data-config": translate({ id: "home.formats.data", message: "Data" }),
  "plain-text": translate({ id: "home.formats.text", message: "Text and email" }),
  "subtitle-timedtext": translate({ id: "home.formats.subtitles", message: "Subtitles" }),
  "bilingual-interchange": translate({
    id: "home.formats.exchange",
    message: "Translation files",
  }),
  "binary-readonly": translate({ id: "home.formats.media", message: "Media and archives" }),
  plugin: translate({ id: "home.formats.plugin", message: "From a plugin" }),
};

function Meter({ level }: { level: number }): ReactNode {
  return (
    <span className={styles.meter} aria-hidden="true">
      {LEVELS.slice(1).map((name, i) => (
        <span key={name} className={i < level ? styles.on : undefined} />
      ))}
    </span>
  );
}

export default function FormatSupport(): ReactNode {
  const { families } = usePluginData("neokapi-front-page") as FrontPageData;
  const byId = new Map(families.map((family) => [family.id, family.formats]));
  const readOnly = translate({ id: "home.formats.readOnly", message: "read only" });
  return (
    <>
      <dl className={styles.families}>
        {FAMILY_IDS.map((id) => (
          <div key={id} className={styles.family}>
            <dt>{LABELS[id]}</dt>
            <dd>
              <ul>
                {(byId.get(id) ?? []).map((format) => (
                  <li key={format.id} title={LEVEL_NAME[LEVELS[format.level]]}>
                    <Link to={`/reference/formats/${format.id}`}>{format.name}</Link>
                    {!format.writes && <span className={styles.readOnly}>{readOnly}</span>}
                    <Meter level={format.level} />
                    <span className={styles.srOnly}>{LEVEL_NAME[LEVELS[format.level]]}</span>
                  </li>
                ))}
              </ul>
            </dd>
          </div>
        ))}
      </dl>
      <ul
        className={styles.legend}
        aria-label={translate({ id: "home.formats.legend", message: "Levels" })}
      >
        {LEVELS.map((name, level) => (
          <li key={name}>
            <Meter level={level} />
            {LEVEL_NAME[name]}
          </li>
        ))}
      </ul>
    </>
  );
}
