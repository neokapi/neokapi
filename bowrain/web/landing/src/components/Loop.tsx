import { Check, RotateCcw } from "lucide-react";
import type { ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { useSectionSignals } from "../useSectionSignals";
import { SECTION_LOOP } from "../sections";
import { DECIDED, DRAFTED, NEXT, NEXT_TITLE, RECEIPT, TITLE, mark, page } from "../sample";
import { Frame, Note, SamplePage } from "./SamplePage";

const DRAFT = page(TITLE, DRAFTED, RECEIPT);
const ASKED = page(DRAFTED);
const TRANSLATED = page(TITLE, DECIDED, RECEIPT);
const NEXT_PAGE = page(NEXT_TITLE, NEXT);

/** The sentences the rule reaches: where each one is, and its words around the term. */
const REACHED = [
  { where: "docs/billing.md", rest: "to see your invoices, then download them." },
  { where: "docs/invites.md", rest: "with the address your invitation came to." },
  { where: "emails/welcome.md", rest: "to finish setting up your team." },
];

/** A button as the apps draw it, inside a picture of the app. */
function FakeButton({ children, tone }: { children: ReactNode; tone: "main" | "plain" }) {
  return (
    <span
      className={`flex min-h-10 min-w-0 flex-1 items-center justify-center rounded-xl px-2 text-sm font-semibold ${
        tone === "main" ? "bg-primary text-primary-foreground" : "border border-border"
      }`}
    >
      {children}
    </span>
  );
}

function Moment({
  n,
  title,
  body,
  children,
}: {
  n: number;
  title: ReactNode;
  body: ReactNode;
  children: ReactNode;
}) {
  return (
    <li className="relative grid gap-6 pb-16 pl-12 last:pb-4 lg:grid-cols-[minmax(0,4fr)_minmax(0,6fr)] lg:gap-14 lg:pl-16">
      <span
        aria-hidden
        className="absolute bottom-0 left-[15px] top-0 w-px bg-border lg:left-[19px]"
      />
      <span
        translate="no"
        className="absolute left-0 top-0 flex h-8 w-8 items-center justify-center rounded-full border border-border bg-background font-display text-sm font-semibold lg:h-10 lg:w-10 lg:text-base"
      >
        {n}
      </span>
      <div className="pt-0.5 lg:sticky lg:top-24 lg:self-start">
        <h3 className="font-display text-2xl font-semibold tracking-tight">{title}</h3>
        <p className="mt-3 max-w-md leading-relaxed text-muted-foreground">{body}</p>
      </div>
      <div className="min-w-0">{children}</div>
    </li>
  );
}

// The loop, told through one sentence. Each picture shows the sentence on its
// page, in the wording the apps use for the action.
export function Loop() {
  const sectionRef = useSectionSignals<HTMLElement>(SECTION_LOOP);

  return (
    <section id="loop" ref={sectionRef} className="border-t border-border/60 bg-secondary/40">
      <div className="mx-auto max-w-6xl px-6 py-24">
        <h2 className="font-display text-4xl font-semibold tracking-tight sm:text-5xl">
          Follow one sentence.
        </h2>
        <p className="mt-4 max-w-xl text-lg text-muted-foreground">
          Fernwell is a made-up company. This is a line from its help page, from the first draft to
          the next one.
        </p>

        <ol className="mt-16">
          <Moment
            n={1}
            title="An agent writes a page"
            body={t(
              "It writes “Login”, then finds that two other files say “Sign in”. It leaves a note for a person to settle.",
            )}
          >
            <Frame path="docs/billing.md" meta={t("Draft by an agent")}>
              <div className="px-5 py-5 sm:px-7">
                <SamplePage
                  tree={DRAFT}
                  highlights={mark(
                    DRAFT,
                    "invoices",
                    "Login",
                    "Two other files say Sign in",
                    "warning",
                  )}
                />
                <div className="mt-4">
                  <Note tone="question" label="Note from the agent">
                    {t("“Login” here, “Sign in” in help/start.md and app/en.json")}
                  </Note>
                </div>
              </div>
            </Frame>
          </Moment>

          <Moment
            n={2}
            title="Ada gets one question"
            body={t(
              "It arrives on Ada's phone with the paragraph it came from. There is nothing to look up first.",
            )}
          >
            <div className="mx-auto max-w-[21rem] rounded-[2.2rem] border border-border bg-card p-2.5 shadow-xl shadow-foreground/5">
              <div className="rounded-[1.7rem] bg-secondary/60 p-2.5 sm:p-4">
                <div className="rounded-3xl border border-border bg-card p-4 sm:p-5">
                  <p className="text-xs text-muted-foreground">Suggested by an agent</p>
                  <p className="mt-2 font-display text-2xl font-semibold leading-tight">
                    Say “Sign in”, not “Login”
                  </p>
                  <div className="mt-4 rounded-xl border border-border p-4">
                    <p translate="no" className="mb-1.5 font-mono text-xs text-muted-foreground">
                      docs/billing.md
                    </p>
                    <SamplePage
                      tree={ASKED}
                      highlights={mark(ASKED, "invoices", "Login", "Say Sign in", "warning")}
                    />
                  </div>
                  <p className="mt-4 text-sm font-medium">Changes 3 sentences</p>
                  <div aria-hidden className="mt-4 flex gap-2">
                    <FakeButton tone="plain">{t("Drop")}</FakeButton>
                    <FakeButton tone="plain">{t("Edit")}</FakeButton>
                    <FakeButton tone="main">{t("Keep")}</FakeButton>
                  </div>
                </div>
              </div>
            </div>
          </Moment>

          <Moment
            n={3}
            title="Ada decides, and sees the effect"
            body={t(
              "Keeping the rule shows every sentence that breaks it, each in its own file. The decision keeps Ada's name and the place it applies.",
            )}
          >
            <Frame title="“Sign in”, not “Login”" meta={t("3 sentences")}>
              <ul className="divide-y divide-border">
                {REACHED.map((r) => (
                  <li key={r.where} className="px-5 py-4 sm:px-7">
                    <p translate="no" className="font-mono text-xs text-muted-foreground">
                      {r.where}
                    </p>
                    <p translate="no" className="mt-1.5">
                      <del className="text-muted-foreground decoration-destructive">Login</del>{" "}
                      <ins className="rounded bg-success/15 px-1 no-underline">Sign in</ins>{" "}
                      {r.rest}
                    </p>
                  </li>
                ))}
              </ul>
              <div className="border-t border-border px-5 py-4 sm:px-7">
                <Note tone="decision" label="Decided by Ada">
                  {t("for the docs, the app and the emails")}
                </Note>
              </div>
            </Frame>
          </Moment>

          <Moment
            n={4}
            title="The languages follow"
            body={t(
              "Only the sentences that changed are translated again. The Norwegian reviewer reads the new one on its page.",
            )}
          >
            <Frame path="docs/billing.md" meta={t("Norwegian")}>
              <div className="px-5 py-5 sm:px-7">
                <SamplePage
                  tree={TRANSLATED}
                  side="nb"
                  highlights={mark(TRANSLATED, "invoices", "Logg på", "Sign in", "warning", "nb")}
                />
                <div aria-hidden className="mt-5 flex max-w-sm gap-2">
                  <FakeButton tone="plain">{t("Reject")}</FakeButton>
                  <FakeButton tone="plain">{t("Edit")}</FakeButton>
                  <FakeButton tone="main">{t("Approve")}</FakeButton>
                </div>
              </div>
            </Frame>
          </Moment>

          <Moment
            n={5}
            title="The next draft starts there"
            body={t(
              "An agent looks up what applies before it writes. If the old word slips in, the check names the sentence.",
            )}
          >
            <Frame path="docs/plans.md" meta={t("Draft by an agent")}>
              <div className="px-5 py-5 sm:px-7">
                <SamplePage
                  tree={NEXT_PAGE}
                  highlights={mark(NEXT_PAGE, "next", "Sign in", "Decided by Ada", "muted")}
                />
                <p className="mt-4 flex items-center gap-2 text-sm font-medium">
                  <Check className="h-4 w-4 text-success" />
                  Follows Ada's decision
                </p>
              </div>
            </Frame>
          </Moment>
        </ol>

        <p className="mt-10 flex items-start gap-3 pl-12 text-muted-foreground lg:pl-16">
          <RotateCcw aria-hidden className="mt-1 h-4 w-4 shrink-0" />A wording that Ada corrects in
          review can become the next question.
        </p>
      </div>
    </section>
  );
}
