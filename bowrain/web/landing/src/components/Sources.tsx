import { useSectionSignals } from "../useSectionSignals";
import { SECTION_SOURCES } from "../sections";
import { docsUrl } from "../links";

// The systems Bowrain reads from, and how translations leave it. Connector
// availability follows the server's connector registry.
export function Sources() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_SOURCES);

  return (
    <section id="sources" ref={sectionRef} className="border-t border-border/60 bg-secondary/40">
      <div className="mx-auto grid max-w-6xl gap-12 px-6 py-24 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        <div>
          <h2 className="font-display text-4xl font-semibold tracking-tight">
            Your content stays where it is.
          </h2>
          <p className="mt-4 text-lg leading-relaxed text-muted-foreground">
            Bowrain reads the files and pages you already have. Translations come back to a
            repository as a pull request. A public project can also publish them as a bundle that a
            build reads without signing in.
          </p>
        </div>

        <dl className="grid content-start gap-x-10 gap-y-8 sm:grid-cols-2">
          <div>
            <dt className="text-sm text-muted-foreground">Repositories</dt>
            <dd translate="no" className="mt-1 font-display text-2xl font-semibold">
              GitHub, GitLab
            </dd>
          </div>
          <div>
            <dt className="text-sm text-muted-foreground">Websites</dt>
            <dd translate="no" className="mt-1 font-display text-2xl font-semibold">
              WordPress, HubSpot
            </dd>
            <dd className="mt-1 text-sm text-muted-foreground">Bowrain reads the text only</dd>
          </div>
          <div>
            <dt className="text-sm text-muted-foreground">Design</dt>
            <dd translate="no" className="mt-1 font-display text-2xl font-semibold">
              Figma
            </dd>
            <dd className="mt-1 text-sm text-muted-foreground">Bowrain reads the text only</dd>
          </div>
          <div>
            <dt className="text-sm text-muted-foreground">Files</dt>
            <dd className="mt-1 font-display text-2xl font-semibold">
              Docs, app strings, office files, subtitles
            </dd>
            <dd className="mt-2 text-sm">
              <a href={docsUrl()} className="text-primary underline-offset-2 hover:underline">
                Read the docs
              </a>
            </dd>
          </div>
        </dl>
      </div>
    </section>
  );
}
