import type { ReactNode } from "react";
import Link from "@docusaurus/Link";
import { translate } from "@docusaurus/Translate";
import { usePluginData } from "@docusaurus/useGlobalData";
import { FAMILY_IDS, type FamilyId, type FrontPageData } from "./formatFamilies";
import styles from "./FormatSupport.module.css";

// Every format kapi reads, by family. A format is marked when kapi only reads
// it, and when its support is experimental (level 0 in the format maturity
// dataset). web/plugins/front-page.mjs picks these fields from the generated
// reference when the site is built.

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

// The names a visitor looks for, where the reference has the name of the
// file standard.
const NAMES: Record<string, string> = {
  openxml: translate({ id: "home.formats.openxml", message: "Word, Excel and PowerPoint" }),
  pdf: "PDF",
};

export default function FormatSupport(): ReactNode {
  const { families } = usePluginData("neokapi-front-page") as FrontPageData;
  const byId = new Map(families.map((family) => [family.id, family.formats]));
  const readOnly = translate({ id: "home.formats.readOnly", message: "read only" });
  const experimental = translate({ id: "home.formats.experimental", message: "experimental" });
  return (
    <dl className={styles.families}>
      {FAMILY_IDS.map((id) => (
        <div key={id} className={styles.family}>
          <dt>{LABELS[id]}</dt>
          <dd>
            <ul>
              {(byId.get(id) ?? []).map((format) => {
                const notes = [
                  !format.writes && readOnly,
                  format.level === 0 && experimental,
                ].filter(Boolean);
                return (
                  <li key={format.id}>
                    <Link to={`/reference/formats/${format.id}`}>
                      {NAMES[format.id] ?? format.name}
                    </Link>
                    {notes.length > 0 && <span className={styles.note}>{notes.join(", ")}</span>}
                  </li>
                );
              })}
            </ul>
          </dd>
        </div>
      ))}
    </dl>
  );
}
