import React from "react";
import Layout from "@theme/Layout";
import Link from "@docusaurus/Link";
import BrowserOnly from "@docusaurus/BrowserOnly";
import Translate, { translate } from "@docusaurus/Translate";
import { Check } from "lucide-react";
import {
  LABS,
  SERIES,
  SAMPLES,
  labById,
  labPath,
  seriesPath,
} from "@neokapi/kapi-learn/curriculum";
import { lastOpened } from "@neokapi/kapi-learn/progress";
import LabCards from "../../components/Learn/LabCards";
import "../../components/Learn/learn.css";

// Learn kapi: the index of the learning labs, read in order; every card is a
// lab page at /learn/<id>. The engine explorers have an index of their own in
// the engine's documentation (docs/framework/explorers.mdx). Static: nothing
// here touches the engine. The "continue" card and the progress bars read this
// browser's progress on the client.

const HERE = "/learn";
const CURRICULUM = SERIES.filter((s) => seriesPath(s.id) === HERE);
const TOTAL_MINUTES = LABS.filter((l) => seriesPath(l.series) === HERE).reduce(
  (n, l) => n + l.minutes,
  0,
);

function ContinueCard(): React.ReactElement | null {
  const last = lastOpened();
  if (!last) return null;
  const lab = labById(last.labId);
  if (!lab) return null;
  const finished = last.progress.done.length >= lab.chapters.length;
  const at = lab.chapters.find((c) => c.id === last.progress.at);
  const href = finished || !at ? labPath(lab) : `${labPath(lab)}?c=${at.id}`;
  return (
    <Link className="kl-continue" to={href}>
      <span className="kl-continue__eyebrow">
        {finished ? "Last finished" : "Continue where you left off"}
      </span>
      <span className="kl-continue__title">{lab.title}</span>
      <span className="kl-continue__sub">
        {finished
          ? "All chapters run. Open it again, or go on to the next lab."
          : at
            ? `Chapter ${lab.chapters.indexOf(at) + 1} of ${lab.chapters.length}: ${at.title}`
            : lab.tagline}
      </span>
    </Link>
  );
}

function SeriesSection({
  index,
  seriesId,
}: {
  index: number;
  seriesId: (typeof SERIES)[number]["id"];
}) {
  const series = SERIES.find((s) => s.id === seriesId)!;
  const sample = SAMPLES[series.sample];
  return (
    <section className="kl-series" aria-labelledby={`series-${series.id}`}>
      <div className="kl-series__head">
        <span className="kl-series__num">Series {index}</span>
        <h2 className="kl-series__title" id={`series-${series.id}`}>
          {series.title}
        </h2>
      </div>
      <p className="kl-series__desc">
        {series.description} <em>{sample.name}:</em> {sample.blurb}
      </p>
      <LabCards series={series.id} />
    </section>
  );
}

export default function LearnIndexPage(): React.ReactElement {
  return (
    <Layout
      title={translate({ id: "learn.page.title", message: "Learn kapi" })}
      description={translate({
        id: "learn.page.description",
        message:
          "Learn kapi by running it: short labs in three sample projects, and one that draws the context graph as it grows, each a session in the real kapi engine running in your browser. Press play, step through the chapters at your own pace, then type your own commands.",
      })}
    >
      <main className="kapi-reference kl-index">
        <div className="kl-index__hero">
          <div>
            <p className="kl-index__eyebrow">
              <Translate id="learn.hero.eyebrow">Learning labs</Translate>
            </p>
            <h1 className="kl-index__title">
              <Translate id="learn.hero.title">Learn kapi by running it</Translate>
            </h1>
            <p className="kl-index__lead">
              <Translate id="learn.hero.lead">
                Every lab is a short session in a sample company's repository, run by the real kapi
                engine in your browser. Press play and the first chapter runs; each Next runs the
                following one, with a line on what it shows. Type your own commands at any point,
                and share a link to the chapter you are on.
              </Translate>
            </p>
            <ul className="kl-index__how">
              <li>
                <Check size={16} aria-hidden="true" />
                <span>
                  <Translate id="learn.hero.how.install">
                    Nothing to install and nothing leaves your machine: the engine downloads once,
                    about 20 MB, when you press play.
                  </Translate>
                </span>
              </li>
              <li>
                <Check size={16} aria-hidden="true" />
                <span>
                  <Translate id="learn.hero.how.order">
                    Read the series in order. Each lab is a few minutes; all of them together are
                    about an hour.
                  </Translate>{" "}
                  ({TOTAL_MINUTES} min)
                </span>
              </li>
              <li>
                <Check size={16} aria-hidden="true" />
                <span>
                  <Translate id="learn.hero.how.samples">
                    The projects are the samples the documentation and the recordings use, so what
                    you see here is what you get on your own machine.
                  </Translate>
                </span>
              </li>
            </ul>
          </div>
          <BrowserOnly>{() => <ContinueCard />}</BrowserOnly>
        </div>

        {CURRICULUM.map((s, i) => (
          <SeriesSection key={s.id} index={i + 1} seriesId={s.id} />
        ))}

        <p className="kl-index__more">
          <Link to="/framework/explorers">
            <Translate id="learn.more.explorers">Engine explorers</Translate>
          </Link>
          <Translate id="learn.more.explorersText">
            {": one part of the engine at a time, on a file of your own."}
          </Translate>
        </p>
      </main>
    </Layout>
  );
}
