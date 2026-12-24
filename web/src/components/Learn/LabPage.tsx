import React, { useCallback, useMemo } from "react";
import Layout from "@theme/Layout";
import Link from "@docusaurus/Link";
import BrowserOnly from "@docusaurus/BrowserOnly";
import { useHistory, useLocation } from "@docusaurus/router";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import {
  isExplorerLab,
  labById,
  labPath,
  labsInSeries,
  nextLab,
  SAMPLES,
  seriesById,
  seriesPath,
  type Lab,
} from "@neokapi/kapi-learn/curriculum";
import { CHAPTER_PARAM, parseLabLink } from "@neokapi/kapi-learn/deeplink";
import { useKapiPlaygroundConfig } from "../KapiPlayground/config";
import { ChunkSafeSuspense } from "../ChunkErrorBoundary";
import { lazyWithRetry } from "../../lib/chunkReload";
import { renderStage } from "./stages";
import "./learn.css";

// The page for one learning lab, at the path labPath gives (routes are added
// by web/plugins/learn-routes.ts). The chrome and the chapter list render on the
// server, so the page reads without JavaScript and a shared link previews;
// the player, with xterm and the engine boot path, is one lazy chunk that
// loads in the browser and fetches nothing until Play. A terminal lab gets
// the lab player; an explorer lab gets the explorer player, whose stage is
// one of the engine explorers (see stages.tsx).

const LazyPlayer = lazyWithRetry(async () => {
  const mod = await import("@neokapi/kapi-learn/player");
  return { default: mod.LabPlayer };
});

const LazyExplorerPlayer = lazyWithRetry(async () => {
  const mod = await import("@neokapi/kapi-learn/player");
  return { default: mod.ExplorerPlayer };
});

// Two layouts for a terminal lab, kept side by side while one is chosen: the
// standard player, with the chapter list beside the stage, and the tour, with
// the steps across the top and the step's card beside the stage. The URL's
// `layout` names the one in use; the switch above the player sets it.
const LazyTourPlayer = lazyWithRetry(async () => {
  const mod = await import("@neokapi/kapi-learn/player");
  return { default: mod.LabPlayerTour };
});

const LAYOUT_PARAM = "layout";
type LabLayout = "rail" | "tour";

function layoutOf(search: string): LabLayout {
  return new URLSearchParams(search).get(LAYOUT_PARAM) === "tour" ? "tour" : "rail";
}

function LayoutSwitch({
  layout,
  onChange,
}: {
  layout: LabLayout;
  onChange: (layout: LabLayout) => void;
}): React.ReactElement {
  const options: { id: LabLayout; label: string }[] = [
    { id: "rail", label: "Chapter list" },
    { id: "tour", label: "Tour" },
  ];
  return (
    <div
      className="kl-layout"
      role="group"
      aria-label="Layout"
      title="Switching restarts the lab at the chapter in view"
    >
      <span className="kl-layout__label">Layout</span>
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          className={`kl-layout__opt${o.id === layout ? " kl-layout__opt--on" : ""}`}
          aria-pressed={o.id === layout}
          onClick={() => onChange(o.id)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export interface LabPageProps {
  labId: string;
}

/** The static reading of a lab: what a crawler, a link preview or a reader without scripts gets. */
function StaticLab({ lab }: { lab: Lab }): React.ReactElement {
  const series = seriesById(lab.series);
  return (
    <div className="kl-static">
      <p className="kl-static__eyebrow">
        {lab.series === "explore" ? (
          <Link to={seriesPath(lab.series)}>{series.title}</Link>
        ) : (
          <>
            <Link to={seriesPath(lab.series)}>Learn kapi</Link> › {series.title}
          </>
        )}
      </p>
      <h1>{lab.title}</h1>
      <p className="kl-static__tagline">{lab.tagline}</p>
      <p>{lab.summary}</p>
      <ol className="kl-static__chapters">
        {lab.chapters.map((ch) => (
          <li key={ch.id}>
            <strong>{ch.title}</strong>
            {ch.command && <code>{ch.command}</code>}
            <span>{ch.narration}</span>
          </li>
        ))}
      </ol>
    </div>
  );
}

function PlayerHost({ lab }: { lab: Lab }): React.ReactElement {
  const assets = useKapiPlaygroundConfig();
  const location = useLocation();
  const history = useHistory();
  const series = seriesById(lab.series);
  const sample = SAMPLES[lab.sample];
  // The link the page opened with, read once per layout. Later chapter
  // changes rewrite the query without re-reading it, so the player is never
  // re-seeded; a layout switch remounts the player, which then opens at the
  // chapter the URL names.
  const layout = layoutOf(location.search);
  const link = useMemo(() => parseLabLink(location.search), [layout]); // eslint-disable-line react-hooks/exhaustive-deps
  const siblings = labsInSeries(lab.series);
  const next = nextLab(lab.id);
  // The player renders plain anchors, so every site path it is handed carries
  // the base URL: "/" in production, a /web/prs/<N>/… slot for a PR preview.
  const { siteConfig } = useDocusaurusContext();
  const base = siteConfig.baseUrl.replace(/\/$/, "");
  const withBase = useCallback((path: string) => `${base}${path}`, [base]);
  const labForPlayer = useMemo(
    () => ({ ...lab, docs: lab.docs.map((d) => ({ ...d, href: withBase(d.href) })) }),
    [lab, withBase],
  );

  const onChapterChange = useCallback(
    (chapterId: string) => {
      const params = new URLSearchParams(window.location.search);
      params.set(CHAPTER_PARAM, chapterId);
      // A shared session is consumed on load; the URL then names the chapter alone.
      params.delete("s");
      history.replace({ pathname: window.location.pathname, search: `?${params.toString()}` });
    },
    [history],
  );

  const setLayout = useCallback(
    (next: LabLayout) => {
      const params = new URLSearchParams(window.location.search);
      if (next === "rail") params.delete(LAYOUT_PARAM);
      else params.set(LAYOUT_PARAM, next);
      const query = params.toString();
      history.replace({ pathname: window.location.pathname, search: query ? `?${query}` : "" });
    },
    [history],
  );

  const shared = {
    lab: labForPlayer,
    series,
    sample,
    assets,
    link,
    onChapterChange,
    indexHref: withBase(seriesPath(lab.series)),
    ...(lab.series === "explore" ? { indexLabel: series.title } : {}),
    position: { index: lab.position, of: siblings.length },
    upNext: next
      ? {
          id: next.id,
          title: next.title,
          tagline: next.tagline,
          href: withBase(labPath(next)),
        }
      : undefined,
  };

  if (isExplorerLab(lab)) return <LazyExplorerPlayer {...shared} renderStage={renderStage} />;
  return (
    <>
      <LayoutSwitch layout={layout} onChange={setLayout} />
      {layout === "tour" ? <LazyTourPlayer {...shared} /> : <LazyPlayer {...shared} />}
    </>
  );
}

export default function LabPage({ labId }: LabPageProps): React.ReactElement {
  const lab = labById(labId);
  if (!lab) {
    return (
      <Layout title="Lab not found">
        <main className="container margin-vert--lg">
          <h1>Lab not found</h1>
          <p>
            No lab is called <code>{labId}</code>. <Link to="/learn">See every lab.</Link>
          </p>
        </main>
      </Layout>
    );
  }
  const series = seriesById(lab.series);
  return (
    <Layout title={`${lab.title} · ${series.title}`} description={`${lab.tagline} ${lab.summary}`}>
      <main className="kapi-reference kl-page">
        <BrowserOnly fallback={<StaticLab lab={lab} />}>
          {() => (
            <ChunkSafeSuspense fallback={<StaticLab lab={lab} />}>
              <PlayerHost lab={lab} />
            </ChunkSafeSuspense>
          )}
        </BrowserOnly>
      </main>
    </Layout>
  );
}
