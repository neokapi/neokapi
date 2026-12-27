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
              <Translate id="home.hero.what">
                neokapi is an open framework for building tools that work with content in context.
                kapi is one you can use today: a desktop app, a command line and tools for your
                agent.
              </Translate>
            </p>
            <div className={styles.heroActions}>
              <Link
                className="button button--primary button--lg"
                to="/kapi/get-started/installation"
              >
                <Translate id="home.hero.install">Install kapi</Translate>
              </Link>
              <Link
                className="button button--outline button--primary button--lg"
                to="/framework/go-quickstart"
              >
                <Translate id="home.hero.build">Build with neokapi</Translate>
              </Link>
            </div>
          </div>
        </div>
        <p className={styles.tryIt}>
          <Translate id="home.hero.try">
            Try it here: open a file, add a term, and see each finding on the page.
          </Translate>
        </p>
        <OpenFile />
      </div>
    </header>
  );
}

interface Item {
  title: string;
  description: string;
  link: string;
}

// translate() rather than <Translate>: a literal in a const never reaches the
// JSX walker, so write-translations would not see it.
const USE: Item[] = [
  {
    title: "Kapi Desktop",
    description: translate({
      id: "home.use.desktop.description",
      message:
        "Open a folder, read each document with its findings on the page, and fix them there.",
    }),
    link: "/kapi/desktop/overview",
  },
  {
    title: translate({ id: "home.use.agent.title", message: "Your agent" }),
    description: translate({
      id: "home.use.agent.description",
      message:
        "It reads your terms and rules before it writes, checks its own work, and leaves the decisions to you.",
    }),
    link: "/kapi/get-started/use-with-claude",
  },
  {
    title: translate({ id: "home.use.cli.title", message: "The command line" }),
    description: translate({
      id: "home.use.cli.description",
      message: "Run the same checks in a terminal and in CI. A failed check stops the build.",
    }),
    link: "/kapi/overview",
  },
];

const BUILD: Item[] = [
  {
    title: translate({ id: "home.build.go.title", message: "Use it from Go" }),
    description: translate({
      id: "home.build.go.description",
      message: "Read a file, change its text and write it back from a program of your own.",
    }),
    link: "/framework/go-quickstart",
  },
  {
    title: translate({ id: "home.build.tool.title", message: "Add a tool" }),
    description: translate({
      id: "home.build.tool.description",
      message: "Write a check or an edit once, and run it on every format.",
    }),
    link: "/contribute/tool-authoring",
  },
  {
    title: translate({ id: "home.build.format.title", message: "Add a format" }),
    description: translate({
      id: "home.build.format.description",
      message: "Read and write a file type of your own, and use every tool on it.",
    }),
    link: "/contribute/formats",
  },
];

const GAINS: Item[] = [
  {
    title: translate({ id: "home.gains.files.title", message: "Works with the files you have" }),
    description: translate({
      id: "home.gains.files.description",
      message:
        "Word, Excel, PowerPoint, Markdown, HTML, JSON and more. Each opens with its headings, tables and styles.",
    }),
    link: "/framework/formats",
  },
  {
    title: translate({ id: "home.gains.check.title", message: "Catches what doesn't fit" }),
    description: translate({
      id: "home.gains.check.description",
      message:
        "The checks compare the text with your terms, your voice and your own rules. Each finding is marked in the document.",
    }),
    link: "/kapi/recipes/verify-content",
  },
  {
    title: translate({ id: "home.gains.write.title", message: "Changes only what you meant" }),
    description: translate({
      id: "home.gains.write.description",
      message:
        "Edits and translations are written to the original file. Its layout, styles and markup don't change.",
    }),
    link: "/kapi/recipes/rewrite-content",
  },
];

function Items({ items, className }: { items: Item[]; className: string }): ReactNode {
  return (
    <ul className={className}>
      {items.map((item) => (
        <li key={item.link}>
          <Heading as="h3" className={styles.itemTitle}>
            <Link to={item.link}>{item.title}</Link>
          </Heading>
          <p className={styles.itemText}>{item.description}</p>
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
        id: "home.meta.what",
        message:
          "neokapi is an open framework for building tools that work with content in context. kapi is one you can use today: a desktop app, a command line and tools for your agent.",
      })}
    >
      <StructuredData />
      <HomepageHeader />
      <main>
        <Section>
          <div className={styles.ways}>
            <div className={styles.way}>
              <Heading as="h2">
                <Translate id="home.use.title">Use it: kapi</Translate>
              </Heading>
              <p className={styles.wayFor}>
                <Translate id="home.use.for">For people who write, and for their agents.</Translate>
              </p>
              <Items items={USE} className={styles.wayItems} />
            </div>
            <div className={styles.way}>
              <Heading as="h2">
                <Translate id="home.build.title">Build with it: neokapi</Translate>
              </Heading>
              <p className={styles.wayFor}>
                <Translate id="home.build.for">
                  For developers who make tools of their own, in Go.
                </Translate>
              </p>
              <Items items={BUILD} className={styles.wayItems} />
            </div>
          </div>
        </Section>
        <Section tinted>
          <Heading as="h2">
            <Translate id="home.gains.title">What you get</Translate>
          </Heading>
          <Items items={GAINS} className={styles.gains} />
        </Section>
        <Section>
          <Heading as="h2">
            <Translate id="home.formats.title">Formats</Translate>
          </Heading>
          <FormatSupport />
          <p className={styles.after}>
            <Link to="/format-maturity">
              <Translate id="home.formats.link">How well each format is supported</Translate> &rarr;
            </Link>
          </p>
        </Section>
        <Section tinted>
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
                  "kapi runs on your machine, without an account. To work as a team, connect the project to {bowrain}, which is built on neokapi. You review together there, and everyone, agents included, uses the same terms and decisions."
                }
              </Translate>
            </p>
            <Link to="/kapi/working-as-a-team">
              <Translate id="home.team.link">How a project joins a team</Translate> &rarr;
            </Link>
          </div>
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
