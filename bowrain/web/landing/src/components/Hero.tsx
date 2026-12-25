import { ArrowRight } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { ReactNode } from "react";
import { BowArc } from "./Logo";
import { GITHUB_URL, KAPI_SITE_URL, SIGNUP_URL } from "../links";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_HERO } from "../sections";
import { CREDITS, DRAFTED, PLAN, RECEIPT, TITLE, mark, page } from "../sample";
import { Frame, Note, SamplePage } from "./SamplePage";

const TITLE_PAGE = page(TITLE);
const DRAFT = page(DRAFTED);
const MEMBER = page(RECEIPT);
const RESET = page(CREDITS);
const RULED = page(PLAN);

/** One paragraph of the page with what is known about it alongside. */
function Row({ children, note }: { children: ReactNode; note: ReactNode }) {
  return (
    <div className="grid gap-x-6 gap-y-2 py-3.5 sm:grid-cols-[minmax(0,1fr)_minmax(0,13rem)] sm:items-start">
      {children}
      {note}
    </div>
  );
}

export function Hero() {
  // Attribute hero CTA events to this section.
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_HERO);

  // Hoisted inline links: keeping these as JSX-expression variables (rather
  // than inline elements split across prettier-wrapped lines with {" "}
  // spacers) lets neokapi-i18n extract the surrounding sentence as a single
  // block with named {neokapiLink}/{githubLink} placeholders.
  const neokapiLink = (
    <a
      href={KAPI_SITE_URL}
      className="underline underline-offset-2 transition hover:text-foreground"
    >
      neokapi
    </a>
  );
  const githubLink = (
    <a
      href={GITHUB_URL}
      target="_blank"
      rel="noopener"
      className="underline underline-offset-2 transition hover:text-foreground"
    >
      View on GitHub
    </a>
  );

  return (
    <section
      id="hero"
      ref={sectionRef}
      className="relative overflow-hidden pb-20 pt-28 grain lg:pb-28 lg:pt-36"
    >
      {/* Atmosphere: the bow arc rising behind the page. */}
      <div className="pointer-events-none absolute inset-x-0 top-0 h-[560px] overflow-hidden">
        <BowArc className="absolute left-1/2 top-10 h-[500px] w-[1400px] -translate-x-1/2 opacity-50" />
      </div>

      <div className="relative z-10 mx-auto grid max-w-6xl items-center gap-12 px-6 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        <div>
          <h1 className="animate-fade-in-up font-display text-5xl font-semibold leading-[1.04] tracking-tight sm:text-6xl">
            Your content,
            <span className="prism-text block pb-1">in context.</span>
          </h1>

          <p className="animate-fade-in-up-delay-1 mt-6 max-w-lg text-lg leading-relaxed text-muted-foreground">
            Every question, finding and translation, on the page it belongs to. Decide once, and
            your team and its agents work from it.
          </p>

          <div className="animate-fade-in-up-delay-2 mt-9 flex flex-col gap-3 sm:flex-row">
            <a
              href={SIGNUP_URL}
              className="group flex items-center justify-center gap-2 rounded-xl bg-primary px-6 py-3 text-base font-medium text-primary-foreground transition hover:opacity-90"
            >
              Start a workspace
              <ArrowRight className="h-5 w-5 transition group-hover:translate-x-0.5" />
            </a>
            <a
              href="#loop"
              className="flex items-center justify-center rounded-xl border border-border bg-card/70 px-6 py-3 text-base font-medium transition hover:border-muted-foreground"
            >
              Follow one sentence
            </a>
          </div>

          <p className="mt-6 text-sm text-muted-foreground">
            Built on {neokapiLink}, the open content engine. {githubLink}
          </p>
        </div>

        <div className="animate-fade-in-up-delay-3">
          <Frame path="docs/billing.md">
            <div className="divide-y divide-border px-5 pb-3 pt-4 sm:px-7">
              <SamplePage tree={TITLE_PAGE} className="pb-2" />
              <Row
                note={
                  <Note tone="finding" label="Finding">
                    {t("“Sign in”, not “Login”")}
                  </Note>
                }
              >
                <SamplePage
                  tree={DRAFT}
                  highlights={mark(DRAFT, "invoices", "Login", "Say Sign in", "destructive")}
                />
              </Row>
              <Row
                note={
                  <Note tone="question" label="Question">
                    {t("“member” or “customer”?")}
                  </Note>
                }
              >
                <SamplePage
                  tree={MEMBER}
                  highlights={mark(MEMBER, "receipt", "member", "Member or customer?", "warning")}
                />
              </Row>
              <Row
                note={
                  <Note tone="ready" label="Norwegian">
                    {t("ready for review")}
                  </Note>
                }
              >
                <SamplePage tree={RESET} />
              </Row>
              <Row
                note={
                  <Note tone="decision" label="Decided by Ada">
                    {t("“plan”, not “tier”")}
                  </Note>
                }
              >
                <SamplePage
                  tree={RULED}
                  highlights={mark(RULED, "plan", "plan", "Decided by Ada", "muted")}
                />
              </Row>
            </div>
          </Frame>
        </div>
      </div>
    </section>
  );
}
