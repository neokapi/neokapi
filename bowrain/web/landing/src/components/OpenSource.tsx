import { GITHUB_URL, KAPI_SITE_URL } from "../links";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_OPEN_SOURCE } from "../sections";

// The engine, hosting it yourself and the way out.
export function OpenSource() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_OPEN_SOURCE);

  // Hoisted so neokapi-i18n extracts the sentence as one block with a named
  // {neokapiLink} placeholder (see Hero.tsx).
  const neokapiLink = (
    <a
      href={KAPI_SITE_URL}
      className="text-primary underline underline-offset-2 transition hover:opacity-80"
    >
      neokapi
    </a>
  );

  return (
    <section id="open-source" ref={sectionRef} className="border-t border-border/60">
      <div className="mx-auto max-w-6xl px-6 py-24">
        <h2 className="max-w-2xl font-display text-4xl font-semibold tracking-tight">
          Built on neokapi, the open content engine.
        </h2>
        <div className="mt-10 grid gap-x-12 gap-y-8 leading-relaxed text-muted-foreground md:grid-cols-3">
          <div>
            <h3 className="font-semibold text-foreground">The engine is open source</h3>
            <p className="mt-2">
              {neokapiLink} opens your files, draws the pages on this site, runs the checks and
              writes edits back. It is Apache-2.0, and it runs on your own machine without Bowrain.
            </p>
          </div>
          <div>
            <h3 className="font-semibold text-foreground">Host it yourself</h3>
            <p className="mt-2">
              The Bowrain server is available as open source or under a commercial license, so you
              can run it on your own infrastructure.
            </p>
          </div>
          <div>
            <h3 className="font-semibold text-foreground">Take your data with you</h3>
            <p className="mt-2">
              Content, terms and content memory export in open formats that other tools read.{" "}
              <a
                href={GITHUB_URL}
                target="_blank"
                rel="noopener"
                className="text-primary underline underline-offset-2 transition hover:opacity-80"
              >
                github.com/neokapi
              </a>
            </p>
          </div>
        </div>
      </div>
    </section>
  );
}
