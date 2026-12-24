import clsx from "clsx";
import Link from "@docusaurus/Link";
import Translate, { translate } from "@docusaurus/Translate";
import useBaseUrl from "@docusaurus/useBaseUrl";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import Layout from "@theme/Layout";
import Heading from "@theme/Heading";

import styles from "./index.module.css";

// Every reader-facing string here goes through Docusaurus's <Translate> /
// translate(). That is not decoration: `write-translations` finds strings by
// STATIC ANALYSIS of these two APIs, so an unwrapped literal never reaches
// code.json and no translation pipeline can see it. This page rendered entirely
// in English in the qps pseudo-locale build until it was wrapped.
//
// JSX text takes <Translate>; strings that live in a data array or a prop take
// translate(), because the JSX walker never sees those.

// A static picture of the question a person gets, with the sentence it came
// from. The buttons carry the labels the app uses. Purely decorative
// (aria-hidden): /the-loop tells the same story in text.
function HeroQuestion() {
  // The path, the words and the sentence are deliberately NOT translated: they
  // are sample content, an English page the question is about.
  const sentence = { path: "docs/billing.md", from: "Login", to: "Sign in" };
  return (
    <div className={styles.heroCard} aria-hidden="true">
      <div className={styles.heroCardBar}>
        <span className={styles.heroDot} data-tone="red" />
        <span className={styles.heroDot} data-tone="amber" />
        <span className={styles.heroDot} data-tone="green" />
        <span className={styles.heroCardLabel}>{sentence.path}</span>
      </div>
      <div className={styles.heroCardBody}>
        <p className={styles.heroCardHint}>
          <Translate id="home.hero.question.by">Suggested by an agent</Translate>
        </p>
        <div className={styles.heroCardTitle}>
          <Translate
            id="home.hero.question.title"
            values={{ to: sentence.to, from: sentence.from }}
          >
            {"Say “{to}”, not “{from}”"}
          </Translate>
        </div>
        <p className={styles.sentence}>
          <span className={styles.ruleFrom}>{sentence.from}</span>{" "}
          <span className={styles.ruleTo}>{sentence.to}</span> to see your invoices, then download
          them.
        </p>
        <div className={styles.answers}>
          <span className={styles.answer}>
            <Translate id="home.hero.question.drop">Drop</Translate>
          </span>
          <span className={styles.answer}>
            <Translate id="home.hero.question.edit">Edit</Translate>
          </span>
          <span className={styles.answer} data-main="true">
            <Translate id="home.hero.question.keep">Keep</Translate>
          </span>
        </div>
      </div>
    </div>
  );
}

function HomepageHeader() {
  return (
    <header className={clsx("hero", styles.heroBanner)}>
      <div className={clsx("container", styles.heroGrid)}>
        <div className={styles.heroIntro}>
          <img
            src={useBaseUrl("/img/hero-logo.png")}
            alt={translate({ id: "home.hero.logoAlt", message: "Bowrain" })}
            className={styles.heroLogo}
          />
          <Heading as="h1" className={clsx("hero__title", styles.heroTitle)}>
            <Translate id="home.hero.title">Your content, in context.</Translate>
          </Heading>
          <p className={styles.heroSubtitle}>
            <Translate id="home.hero.subtitle">
              Every question, finding and translation, on the page it belongs to. Decide once, and
              your team and its agents work from it.
            </Translate>
          </p>
          <div className={styles.buttons}>
            <Link className={clsx("button button--lg", styles.tryButton)} to="/the-loop">
              <Translate id="home.cta.loop">Follow one sentence</Translate>
            </Link>
            <Link className="button button--secondary button--lg" to="/quickstart">
              <Translate id="home.cta.getStarted">Get started</Translate>
            </Link>
          </div>
        </div>
        <div className={styles.heroAside}>
          <HeroQuestion />
        </div>
      </div>
    </header>
  );
}

type ProductItem = {
  title: string;
  description: string;
  link: string;
  linkText: string;
};

// A data array, so the strings need translate() rather than <Translate>: the
// JSX walker never sees a string literal sitting in a const. This is the case
// @neokapi/i18n-react-lint flags in the app codebases, and it applies here for
// the same reason.
const BowrainFeatures: ProductItem[] = [
  {
    title: translate({ id: "home.feature.review.title", message: "Review on the page" }),
    description: translate({
      id: "home.feature.review.body",
      message:
        "Read a translation beside its source, in the document it belongs to, on the web or on your phone.",
    }),
    link: "/server/review",
    linkText: translate({ id: "home.feature.review.link", message: "Review" }),
  },
  {
    title: translate({ id: "home.feature.graph.title", message: "One set of rules" }),
    description: translate({
      id: "home.feature.graph.body",
      message:
        "Projects share the words, the voice and the approved translations. Each rule keeps who decided it and where it applies.",
    }),
    link: "/server/context",
    linkText: translate({ id: "home.feature.graph.link", message: "Context" }),
  },
  {
    title: translate({ id: "home.feature.connectors.title", message: "Your content stays put" }),
    description: translate({
      id: "home.feature.connectors.body",
      message:
        "Bowrain reads the repositories, websites and design files you already have, and delivers approved text back.",
    }),
    link: "/server/connectors",
    linkText: translate({ id: "home.feature.connectors.link", message: "Connectors" }),
  },
  {
    title: translate({ id: "home.feature.current.title", message: "Every language up to date" }),
    description: translate({
      id: "home.feature.current.body",
      message:
        "When a page changes, Bowrain translates the changed sentences again. When a rule changes, it checks the translations the rule reaches.",
    }),
    link: "/server/staying-up-to-date",
    linkText: translate({
      id: "home.feature.current.link",
      message: "How content stays up to date",
    }),
  },
];

function ProductCard({ title, description, link, linkText }: ProductItem) {
  return (
    <div className={clsx("col col--6")}>
      <div className="text--center padding-horiz--md padding-vert--md">
        <Heading as="h3">{title}</Heading>
        <p>{description}</p>
        <Link to={link}>{linkText} &rarr;</Link>
      </div>
    </div>
  );
}

function HomepageFeatures() {
  return (
    <section className={styles.features}>
      <div className="container">
        <div className="row margin-bottom--xl">
          {BowrainFeatures.map((props, idx) => (
            <ProductCard key={idx} {...props} />
          ))}
        </div>
      </div>
    </section>
  );
}

export default function Home() {
  const { siteConfig } = useDocusaurusContext();
  return (
    <Layout
      title={siteConfig.title}
      description={translate({
        id: "home.meta.description",
        message:
          "Your content, in context. Every question, finding and translation, on the page it belongs to. Decide once, and your team and its agents work from it.",
      })}
    >
      <HomepageHeader />
      <main>
        <HomepageFeatures />
      </main>
    </Layout>
  );
}
