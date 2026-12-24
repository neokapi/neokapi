import type { ReactNode } from "react";
import clsx from "clsx";
import Link from "@docusaurus/Link";
import Translate, { translate } from "@docusaurus/Translate";
import useBaseUrl from "@docusaurus/useBaseUrl";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import Layout from "@theme/Layout";
import Heading from "@theme/Heading";
import AuthorsNote from "../components/home/AuthorsNote";
import FormatSupport from "../components/home/FormatSupport";
import StructuredData from "../components/home/StructuredData";
import OpenFile from "../components/open-file/OpenFile";

import styles from "./index.module.css";

function HomepageHeader() {
  const { siteConfig } = useDocusaurusContext();
  return (
    <header className={styles.heroBanner}>
      <div className="container">
        <div className={styles.heroIntro}>
          <img
            src={useBaseUrl("/img/logo.png")}
            alt={translate({ id: "home.hero.logoAlt", message: "neokapi" })}
            className={styles.heroLogo}
          />
          <div>
            <Heading as="h1" className={styles.heroTitle}>
              {siteConfig.tagline}
            </Heading>
            <p className={styles.heroSubtitle}>
              <Translate id="home.hero.subtitle">
                Open a document and see it as its reader does, with its terms and findings marked on
                the page. Each fix goes back into the original file.
              </Translate>
            </p>
          </div>
        </div>
        <OpenFile />
      </div>
    </header>
  );
}

interface Card {
  title: string;
  description: string;
  code?: string;
  link: string;
  linkText: string;
}

// translate() rather than <Translate>: a literal in a const never reaches the
// JSX walker, so write-translations would not see it.
const STEPS: Card[] = [
  {
    title: translate({ id: "home.steps.open.title", message: "Open and show" }),
    description: translate({
      id: "home.steps.open.description",
      message:
        "neokapi reads documents, data and office files into one content model, and draws each on the page with its headings, tables and styles.",
    }),
    link: "/framework/content-model",
    linkText: translate({ id: "home.steps.open.link", message: "The content model" }),
  },
  {
    title: translate({ id: "home.steps.check.title", message: "Check" }),
    description: translate({
      id: "home.steps.check.description",
      message:
        "It checks the text against your terms, your voice and your own rules. Each finding names its place in the document.",
    }),
    link: "/kapi/recipes/verify-content",
    linkText: translate({ id: "home.steps.check.link", message: "Check content like tests" }),
  },
  {
    title: translate({ id: "home.steps.write.title", message: "Write back" }),
    description: translate({
      id: "home.steps.write.description",
      message:
        "An edit or a translation goes back into the file it came from. The layout, the styles and the markup around it stay as they were.",
    }),
    link: "/kapi/recipes/rewrite-content",
    linkText: translate({ id: "home.steps.write.link", message: "Edit content" }),
  },
];

const WAYS: Card[] = [
  {
    title: "Kapi Desktop",
    description: translate({
      id: "home.ways.desktop.description",
      message:
        "Open a folder, read each document with its findings on the page, and fix them there.",
    }),
    link: "/kapi/desktop/overview",
    linkText: translate({ id: "home.ways.desktop.link", message: "Kapi Desktop" }),
  },
  {
    title: translate({ id: "home.ways.agent.title", message: "Your agent" }),
    description: translate({
      id: "home.ways.agent.description",
      message:
        "It reads the project's rules before it writes, checks its own work, and leaves the decisions to you.",
    }),
    link: "/kapi/get-started/use-with-claude",
    linkText: translate({ id: "home.ways.agent.link", message: "Use with your agent" }),
  },
  {
    title: translate({ id: "home.ways.cli.title", message: "The command line" }),
    description: translate({
      id: "home.ways.cli.description",
      message: "Run the same checks in a terminal and in CI. A finding that fails stops the build.",
    }),
    code: "kapi check docs/",
    link: "/kapi/get-started/quickstart",
    linkText: translate({ id: "home.ways.cli.link", message: "Quick start" }),
  },
  {
    title: "Go",
    description: translate({
      id: "home.ways.go.description",
      message: "Build the readers, the writers and the tools into a program of your own.",
    }),
    code: "github.com/neokapi/neokapi",
    link: "/framework/go-quickstart",
    linkText: translate({ id: "home.ways.go.link", message: "Go quickstart" }),
  },
];

function Cards({ cards }: { cards: Card[] }): ReactNode {
  return (
    <ul className={styles.cards}>
      {cards.map((card) => (
        <li key={card.link} className={styles.card}>
          <Heading as="h3" className={styles.cardTitle}>
            {card.title}
          </Heading>
          <p className={styles.cardText}>{card.description}</p>
          {card.code && <code className={styles.cardCode}>{card.code}</code>}
          <Link to={card.link}>{card.linkText} &rarr;</Link>
        </li>
      ))}
    </ul>
  );
}

function Section({ tinted, children }: { tinted?: boolean; children: ReactNode }): ReactNode {
  return (
    <section className={clsx(styles.section, tinted && styles.tinted)}>
      <div className="container">{children}</div>
    </section>
  );
}

export default function Home(): ReactNode {
  const { siteConfig } = useDocusaurusContext();
  return (
    <Layout
      title={siteConfig.title}
      description={translate({
        id: "home.meta.description",
        message:
          "The open content engine for people and AI agents. Open a document and see its terms and findings marked on the page, check it against your own rules, and write each fix back into the original file. Built in Go.",
      })}
    >
      <StructuredData />
      <HomepageHeader />
      <main>
        <Section>
          <Heading as="h2">
            <Translate id="home.steps.title">What the engine does</Translate>
          </Heading>
          <Cards cards={STEPS} />
        </Section>
        <Section tinted>
          <Heading as="h2">
            <Translate id="home.ways.title">Four ways to use it</Translate>
          </Heading>
          <Cards cards={WAYS} />
          <Link className="button button--primary" to="/kapi/get-started/installation">
            <Translate id="home.ways.install">Install kapi</Translate>
          </Link>
        </Section>
        <Section>
          <div className={styles.team}>
            <Heading as="h2">
              <Translate id="home.team.title">Working as a team</Translate>
            </Heading>
            <p>
              <Translate
                id="home.team.text"
                values={{
                  bowrain: <Link href="https://bowrain.cloud">Bowrain</Link>,
                }}
              >
                {
                  "kapi works on one machine and needs no account. {bowrain}, built on neokapi, shares a project's terms, decisions and reviews with a team and its agents."
                }
              </Translate>
            </p>
            <Link to="/kapi/working-as-a-team">
              <Translate id="home.team.link">How a project joins a team</Translate> &rarr;
            </Link>
          </div>
        </Section>
        <Section tinted>
          <Heading as="h2">
            <Translate id="home.formats.title">Formats and how well each is supported</Translate>
          </Heading>
          <FormatSupport />
          <p className={styles.after}>
            <Link to="/format-maturity">
              <Translate id="home.formats.link">How each level is measured</Translate> &rarr;
            </Link>
          </p>
        </Section>
        <Section>
          <p className={styles.after}>
            <Translate
              id="home.family.i18nText"
              values={{ library: <Link to="/react/introduction">neokapi-i18n</Link> }}
            >
              {
                "Also from this project: {library}, a library that extracts a React app's strings when it is built."
              }
            </Translate>
          </p>
          <AuthorsNote />
        </Section>
      </main>
    </Layout>
  );
}
