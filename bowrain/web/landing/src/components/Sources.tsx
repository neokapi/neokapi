import { t } from "@neokapi/i18n-react/runtime";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_SOURCES } from "../sections";
import { docsUrl } from "../links";
import { DECIDED, RECEIPT, TITLE, mark, page } from "../sample";
import { Frame, Note, SamplePage } from "./SamplePage";

const DOCUMENT = page(TITLE, DECIDED, RECEIPT);

// The pages of the made-up company's help center: document names, so data.
const PAGES = ["Get started", "Billing", "Invite your team"];

// What Bowrain connects to, and what a team can build on its API. Connector
// availability follows the server's connector registry.
export function Sources() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_SOURCES);

  return (
    <section id="sources" ref={sectionRef} className="border-t border-border/60 bg-secondary/40">
      <div className="mx-auto max-w-6xl px-6 py-24">
        <h2 className="max-w-2xl font-display text-4xl font-semibold tracking-tight sm:text-5xl">
          Bowrain connects where your team works.
        </h2>

        <div className="mt-14 grid gap-16 lg:grid-cols-[minmax(0,4fr)_minmax(0,8fr)]">
          <div>
            <h3 className="text-lg font-semibold">Connect what you use</h3>
            <dl className="mt-6 space-y-7">
              <div>
                <dt translate="no" className="font-display text-2xl font-semibold">
                  GitHub, GitLab
                </dt>
                <dd className="mt-1 text-muted-foreground">
                  Translations come back as a pull request.
                </dd>
              </div>
              <div>
                <dt translate="no" className="font-display text-2xl font-semibold">
                  WordPress, HubSpot, Figma
                </dt>
                <dd className="mt-1 text-muted-foreground">
                  Bowrain reads the text and never changes it there.
                </dd>
              </div>
              <div>
                <dt className="font-display text-2xl font-semibold">Your files</dt>
                <dd className="mt-1 text-muted-foreground">
                  Docs, app strings, office files and subtitles.
                </dd>
              </div>
            </dl>
          </div>

          <div>
            <h3 className="text-lg font-semibold">Build it into your own tools</h3>
            <p className="mt-2 max-w-xl text-pretty text-muted-foreground">
              The API behind our own apps is open to yours. Show a page with its terms, decisions
              and translations inside your CMS, or build a native app of your own.
            </p>

            <figure className="mt-6">
              <Frame title={t("Fernwell help center")} meta={t("Editing")}>
                <div className="grid sm:grid-cols-[9.5rem_minmax(0,1fr)]">
                  <ul
                    translate="no"
                    className="hidden space-y-1 border-r border-border bg-secondary/40 p-3 text-sm sm:block"
                  >
                    {PAGES.map((name) => (
                      <li
                        key={name}
                        className={
                          name === "Billing"
                            ? "rounded-md bg-card px-2 py-1.5 font-medium"
                            : "px-2 py-1.5 text-muted-foreground"
                        }
                      >
                        {name}
                      </li>
                    ))}
                  </ul>
                  <div className="grid md:grid-cols-[minmax(0,1fr)_14rem]">
                    <div className="px-5 py-5 sm:px-6">
                      <SamplePage
                        tree={DOCUMENT}
                        highlights={mark(
                          DOCUMENT,
                          "invoices",
                          "Sign in",
                          "Decided by Ada",
                          "muted",
                        )}
                      />
                    </div>
                    <div className="space-y-3 border-t border-border p-4 md:border-t-0 md:border-l">
                      <p className="text-xs text-muted-foreground">From Bowrain</p>
                      <Note tone="decision" label="Decided by Ada">
                        {t("“Sign in”, not “Login”")}
                      </Note>
                      <Note tone="ready" label="Norwegian">
                        {t("ready for review")}
                      </Note>
                    </div>
                  </div>
                </div>
              </Frame>
              <figcaption className="mt-4 text-muted-foreground">
                An example: a CMS shows what is decided about the page an editor has open.
              </figcaption>
            </figure>

            <p className="mt-5 flex flex-wrap gap-x-5 gap-y-1 text-sm">
              <a
                href={`${docsUrl()}developer/server`}
                className="text-primary underline-offset-2 hover:underline"
              >
                Read about the API
              </a>
              <a
                href={`${docsUrl()}connect/mcp`}
                className="text-primary underline-offset-2 hover:underline"
              >
                Connect an AI assistant
              </a>
            </p>
          </div>
        </div>
      </div>
    </section>
  );
}
