import Link from "@docusaurus/Link";
import Translate, { translate } from "@docusaurus/Translate";
import { usePluginData } from "@docusaurus/useGlobalData";
import Layout from "@theme/Layout";
import Heading from "@theme/Heading";

import styles from "./index.module.css";

// The overview of these docs: where to start, where to get help, and the most
// wanted pages of each section. A page is listed by its id in sidebars.ts. Its
// name and address come from the page itself (the page-names plugin in
// docusaurus.config.ts), so the overview follows the menu.
//
// Every other string goes through translate(), so that write-translations
// finds it.

type Page = { label: string; path: string };

/** A page by its id. An id that names no page fails the build. */
function usePage(id: string): Page {
  const page = (usePluginData("page-names") as Record<string, Page>)[id];
  if (!page) throw new Error(`The overview lists "${id}", and there is no such page.`);
  return page;
}

function PageLink({ id }: { id: string }) {
  const page = usePage(id);
  return <Link to={page.path}>{page.label}</Link>;
}

type Entry = { id: string; line: string };

const start: Entry[] = [
  {
    id: "getting-started/introduction",
    line: translate({ id: "overview.start.introduction", message: "What Bowrain is and where you work." }),
  },
  {
    id: "getting-started/quickstart",
    line: translate({
      id: "overview.start.quickstart",
      message: "Your first document, from upload to approval.",
    }),
  },
  {
    id: "getting-started/finding-your-way",
    line: translate({ id: "overview.start.places", message: "What each place in the app is for." }),
  },
];

const help: Entry[] = [
  {
    id: "server/troubleshooting",
    line: translate({ id: "overview.help.troubleshooting", message: "What to do when something fails." }),
  },
  {
    id: "server/faq",
    line: translate({ id: "overview.help.faq", message: "Short answers about credits, hosting and your data." }),
  },
  {
    id: "server/security-and-privacy",
    line: translate({
      id: "overview.help.security",
      message: "Who can see your content and where it is stored.",
    }),
  },
];

type Section = { title: string; line: string; pages: string[] };

const sections: Section[] = [
  {
    title: translate({ id: "overview.work.title", message: "Work in Bowrain" }),
    line: translate({ id: "overview.work.line", message: "Decide, read and correct." }),
    pages: [
      "server/review",
      "server/review-on-your-phone",
      "server/documents",
      "server/desktop-app",
    ],
  },
  {
    title: translate({ id: "overview.context.title", message: "Words and voice" }),
    line: translate({ id: "overview.context.line", message: "Set what your team writes by." }),
    pages: ["server/context", "server/context-scan", "server/terminology", "server/context-voice"],
  },
  {
    title: translate({ id: "overview.members.title", message: "Your workspace" }),
    line: translate({ id: "overview.members.line", message: "Invite people and see what you use." }),
    pages: ["server/workspaces", "server/members-and-roles", "server/billing-and-credits"],
  },
  {
    title: translate({ id: "overview.tools.title", message: "Connect your tools" }),
    line: translate({ id: "overview.tools.line", message: "Bring in content from where it is kept." }),
    pages: [
      "server/connectors",
      "server/connectors/github",
      "server/connectors/wordpress",
      "server/connectors/hubspot",
      "server/connectors/figma",
    ],
  },
  {
    title: translate({ id: "overview.repository.title", message: "Work from a repository" }),
    line: translate({ id: "overview.repository.line", message: "Send files and fetch translations." }),
    pages: ["connect/index", "connect/push-and-pull", "connect/ci", "connect/mcp"],
  },
  {
    title: translate({ id: "overview.hosting.title", message: "Self-hosting" }),
    line: translate({ id: "overview.hosting.line", message: "Run Bowrain on your own servers." }),
    pages: ["server/overview", "server/self-hosting", "server/backup-and-update"],
  },
  {
    title: translate({ id: "overview.developers.title", message: "Developers" }),
    line: translate({ id: "overview.developers.line", message: "Learn how Bowrain is built." }),
    pages: ["developer/index", "developer/architecture/system", "developer/local-development"],
  },
];

function Entries({ entries }: { entries: Entry[] }) {
  return (
    <ul className={styles.entries}>
      {entries.map(({ id, line }) => (
        <li key={id}>
          <PageLink id={id} />
          <span className={styles.line}>{line}</span>
        </li>
      ))}
    </ul>
  );
}

export default function Overview() {
  return (
    <Layout
      title={translate({ id: "overview.meta.title", message: "Documentation" })}
      description={translate({
        id: "overview.meta.description",
        message: "Where to start with Bowrain, where to get help, and the pages for each kind of work.",
      })}
    >
      <main className={`container ${styles.overview}`}>
        <Heading as="h1">
          <Translate id="overview.title">Bowrain documentation</Translate>
        </Heading>
        <p className={styles.lead}>
          <Translate id="overview.lead">
            How to review text, keep your team's words and voice, and connect your content.
          </Translate>
        </p>
        <div className={styles.first}>
          <section>
            <Heading as="h2">
              <Translate id="overview.start.title">Start here</Translate>
            </Heading>
            <Entries entries={start} />
          </section>
          <section className={styles.help}>
            <Heading as="h2">
              <Translate id="overview.help.title">Get help</Translate>
            </Heading>
            <Entries entries={help} />
          </section>
        </div>
        <div className={styles.sections}>
          {sections.map(({ title, line, pages }) => (
            <section key={title}>
              <Heading as="h2">{title}</Heading>
              <p className={styles.line}>{line}</p>
              <ul className={styles.pages}>
                {pages.map((id) => (
                  <li key={id}>
                    <PageLink id={id} />
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </div>
      </main>
    </Layout>
  );
}
