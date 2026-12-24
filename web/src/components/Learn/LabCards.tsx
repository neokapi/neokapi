import React from "react";
import Link from "@docusaurus/Link";
import BrowserOnly from "@docusaurus/BrowserOnly";
import { Play } from "lucide-react";
import { labPath, labsInSeries, type Lab, type SeriesId } from "@neokapi/kapi-learn/curriculum";
import { allProgress } from "@neokapi/kapi-learn/progress";
import "./learn.css";

// The cards of one series, each a link to its lab's page. Static but for the
// progress bars, which read this browser's progress on the client.

/**
 * The level of the card titles, one below the heading the cards stand under. A
 * number, because a document's text attributes are translated with its text.
 */
type CardLevel = 2 | 3;

function LabCard({
  lab,
  done,
  level,
}: {
  lab: Lab;
  done: number;
  level: CardLevel;
}): React.ReactElement {
  const Title = `h${level}` as const;
  const commands = lab.chapters.filter((c) => c.command).length;
  const playground = lab.chapters.length === 0;
  const pct = playground ? 0 : Math.round((done / lab.chapters.length) * 100);
  return (
    <li>
      <Link className={`kl-card kl-card--${lab.sample}`} to={labPath(lab)}>
        <div className="kl-card__poster" aria-hidden="true">
          <span className="kl-card__num">{String(lab.position).padStart(2, "0")}</span>
          <span className="kl-card__meta">
            {playground ? "Playground" : `${lab.chapters.length} chapters`}
            <br />
            {commands > 0 ? `${commands} commands, ` : ""}
            {lab.minutes} min
          </span>
          <span className="kl-card__play">
            <Play size={18} fill="currentColor" />
          </span>
        </div>
        {pct > 0 && (
          <div className="kl-card__progress" aria-label={`${pct}% done`}>
            <span style={{ width: `${pct}%` }} />
          </div>
        )}
        <div className="kl-card__body">
          <Title className="kl-card__title">{lab.title}</Title>
          <p className="kl-card__tagline">{lab.tagline}</p>
          <ul className="kl-card__concepts" aria-label="Concepts">
            {lab.concepts.slice(0, 4).map((c) => (
              <li key={c}>{c}</li>
            ))}
          </ul>
        </div>
      </Link>
    </li>
  );
}

function Cards({
  labs,
  progress,
  level,
}: {
  labs: Lab[];
  progress: ReturnType<typeof allProgress>;
  level: CardLevel;
}): React.ReactElement {
  return (
    <ul className="kl-cards">
      {labs.map((lab) => (
        <LabCard key={lab.id} lab={lab} done={progress[lab.id]?.done.length ?? 0} level={level} />
      ))}
    </ul>
  );
}

export default function LabCards({
  series,
  level = 3,
}: {
  series: SeriesId;
  level?: CardLevel;
}): React.ReactElement {
  const labs = labsInSeries(series);
  return (
    <BrowserOnly fallback={<Cards labs={labs} progress={{}} level={level} />}>
      {() => <Cards labs={labs} progress={allProgress()} level={level} />}
    </BrowserOnly>
  );
}
