import { Bot, Globe2, Smartphone } from "lucide-react";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_APPS } from "../sections";
import { docsUrl } from "../links";
import { DECIDED, RECEIPT, mark, page } from "../sample";
import { SamplePage } from "./SamplePage";

const FIRST = page(DECIDED);
const SECOND = page(RECEIPT);

const RELEASES_URL = "https://github.com/neokapi/neokapi/releases";

// Where a sentence can be opened: the pull request it changes in, and the apps.
export function Apps() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_APPS);

  const phone = (
    <>
      <h3 className="font-semibold">On your phone</h3>
      <p className="mt-1 text-muted-foreground">
        Swipe right to approve, left to reject, up to decide later. In beta on iOS.
      </p>
    </>
  );
  const browser = (
    <>
      <h3 className="font-semibold">In the browser and on the desktop</h3>
      <p className="mt-1 text-muted-foreground">
        Nothing to install, or a native app for macOS, Windows and Linux.
      </p>
    </>
  );
  const agent = (
    <>
      <h3 className="font-semibold">In your AI agent</h3>
      <p className="mt-1 text-muted-foreground">
        The agent asks what applies to the file it is editing, and checks its work before you see
        it.
      </p>
    </>
  );

  return (
    <section id="apps" ref={sectionRef} className="border-t border-border/60">
      <div className="mx-auto max-w-6xl px-6 py-24">
        <h2 className="max-w-2xl font-display text-4xl font-semibold tracking-tight sm:text-5xl">
          The same sentence, on every screen.
        </h2>

        <div className="mt-14 grid items-start gap-12 lg:grid-cols-[minmax(0,7fr)_minmax(0,5fr)]">
          <figure>
            <div className="overflow-hidden rounded-2xl border border-border bg-card shadow-xl shadow-foreground/5">
              <div className="border-b border-border bg-secondary/60 px-5 py-3 text-sm">
                <span translate="no" className="font-semibold">
                  bowrain
                </span>{" "}
                <span className="text-muted-foreground">commented on your pull request</span>
              </div>
              <div className="px-5 py-5 sm:px-7">
                <p className="font-semibold">2 sentences change</p>
                <ul className="mt-4 space-y-5">
                  <li className="border-l-2 border-border pl-4">
                    <SamplePage
                      tree={FIRST}
                      highlights={mark(FIRST, "invoices", "Sign in", "Decided by Ada", "muted")}
                    />
                    <p className="mt-1 text-sm text-muted-foreground">
                      Needs Norwegian and German.{" "}
                      <span className="text-primary underline underline-offset-2">
                        Open on its page
                      </span>
                    </p>
                  </li>
                  <li className="border-l-2 border-border pl-4">
                    <SamplePage tree={SECOND} />
                    <p className="mt-1 text-sm text-muted-foreground">
                      Translated before, so it is recycled.{" "}
                      <span className="text-primary underline underline-offset-2">
                        Open on its page
                      </span>
                    </p>
                  </li>
                </ul>
              </div>
            </div>
            <figcaption className="mt-4 text-muted-foreground">
              A pull request lists the sentences it changes. Each one opens on its page.
            </figcaption>
          </figure>

          <ul className="space-y-9 lg:pt-3">
            <li className="flex gap-4">
              <Smartphone aria-hidden className="mt-0.5 h-5 w-5 shrink-0 text-primary" />
              <div>{phone}</div>
            </li>
            <li className="flex gap-4">
              <Globe2 aria-hidden className="mt-0.5 h-5 w-5 shrink-0 text-primary" />
              <div>
                {browser}
                <p className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
                  <a
                    href={`${docsUrl()}installation`}
                    className="text-primary underline-offset-2 hover:underline"
                  >
                    macOS
                  </a>
                  <a
                    href={RELEASES_URL}
                    target="_blank"
                    rel="noopener"
                    className="text-primary underline-offset-2 hover:underline"
                  >
                    Windows and Linux
                  </a>
                </p>
              </div>
            </li>
            <li className="flex gap-4">
              <Bot aria-hidden className="mt-0.5 h-5 w-5 shrink-0 text-primary" />
              <div>{agent}</div>
            </li>
          </ul>
        </div>
      </div>
    </section>
  );
}
