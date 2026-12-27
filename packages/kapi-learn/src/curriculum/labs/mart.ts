// The content engine labs share the KapiMart sample.
//
// KapiMart is a storefront for small retailers: an interface catalog in
// nested JSON, an About page in Markdown, three locales at different stages,
// terms and a content memory. The labs run the engine's own verbs on it,
// ad hoc first and then inside a project it sets up itself.

import type { Lab } from "../types.ts";

const DOCS = {
  contentModel: { label: "The content model", href: "/framework/content-model" },
  inline: { label: "Inline formatting", href: "/framework/inline-formatting" },
  formats: { label: "Formats", href: "/framework/formats" },
  tools: { label: "Tools", href: "/framework/tools" },
  flows: { label: "Flows", href: "/framework/flows" },
  prompts: { label: "Prompts", href: "/framework/prompts" },
  checks: { label: "Checks", href: "/framework/checks" },
  memory: { label: "Content memory", href: "/framework/content-memory" },
  terms: { label: "Terminology", href: "/framework/terminology" },
  firstProject: { label: "Your first project", href: "/kapi/get-started/first-project" },
  preview: { label: "Use neokapi from Go", href: "/framework/go-quickstart" },
  pseudo: { label: "Test the layout", href: "/kapi/recipes/pseudo-translate" },
};

export const martFormats: Lab = {
  id: "mart-formats",
  series: "engine",
  position: 1,
  title: "Preview a storefront",
  tagline: "Check prices and plural messages, then export the About page as HTML.",
  summary:
    "Prepare a test catalog for KapiMart. Check that shoppers can still see the price and the right wording for one item or several. Then see how the same content model converts a Markdown heading to HTML.",
  sample: "mart",
  concepts: ["content model", "block", "run", "inline code", "reader and writer", "round trip"],
  docs: [DOCS.contentModel, DOCS.inline, DOCS.formats, DOCS.pseudo, DOCS.preview],
  minutes: 5,
  chapters: [
    {
      id: "tree",
      title: "A storefront's content",
      narration:
        "Start with the English messages in en.json. Look for the navigation labels and product prices. The About page lives in a separate Markdown file.",
      command: "ls src",
      expect: ["en.json", "about.md"],
      look: { file: "src/en.json", view: "preview" },
    },
    {
      id: "stats",
      title: "Measure the catalog",
      narration:
        "Use the word count to estimate the translation work. The block count is the number of messages to review.",
      command: "kapi inspect --stats src/en.json",
      expect: ["Words:", "Blocks:"],
    },
    {
      id: "inspect-json",
      title: "The catalog as blocks",
      narration:
        "Find Home. The block key nav.home gives its path in the catalog. The revision identifies the version you read.",
      command: "kapi inspect src/en.json | head -30",
      expect: ['"nav.home"'],
      look: { file: "src/en.json", view: "blocks" },
    },
    {
      id: "inspect-md",
      title: "The page as blocks",
      narration:
        "Find About KapiMart. Its block has the role heading. Look at the path of the paragraph below it and compare it with the JSON key.",
      command: "kapi inspect src/about.md | head -34",
      expect: ['"about-kapimart/p"', '"role": "heading"'],
      look: { file: "src/about.md", view: "blocks" },
    },
    {
      id: "plural",
      title: "Find the cart summary",
      narration:
        "One block contains both ways to describe the cart. The value of count selects the one or other branch. Find the words in each branch that need to change.",
      command: "kgrep plural src/en.json",
      expect: ["{count, plural"],
    },
    {
      id: "pseudo",
      title: "Generate a test catalog",
      narration:
        "Generate an accented copy of the English catalog for layout testing. Expect the words to change while the keys and placeholder names stay the same.",
      command: "kapi pseudo-translate src/en.json -o src/qps.json",
      expect: ["completed"],
    },
    {
      id: "placeholders",
      title: "Check the price and item count",
      narration:
        "Look for {price} beside the accented word for each. Check that the cart summary still has one and other branches and that the words inside both changed.",
      command: "grep -n 'price_each|summary' src/qps.json",
      expect: ["{price} éàćĥ", "{count, plural, one {# îťéḿ ", "other {# îťéḿš "],
      look: { file: "src/qps.json", view: "raw" },
    },
    {
      id: "convert",
      title: "Export the About page",
      narration:
        "The Markdown reader records the heading level. The HTML writer uses it to select the tag for the page title.",
      command: "kconv src/about.md -o src/about.html",
    },
    {
      id: "html",
      title: "Check the heading levels",
      narration:
        "Find the page title in h1 and the first section title in h2. Compare their order with the Markdown page.",
      command: "head -12 src/about.html",
      expect: ["<h1>About KapiMart</h1>", "<h2>Built for the way small shops actually work</h2>"],
      look: { file: "src/about.html", view: "preview" },
    },
    {
      id: "formats",
      title: "What the engine reads and writes",
      narration:
        "Each format has a reader and, where it can write back, a writer, with its edit fidelity named. A faithful writer changes only the bytes of the text that changed.",
      command: "kapi formats",
      expect: ["openxml", "faithful"],
    },
  ],
  tryNext: [
    "kconv src/about.md -o src/about.dclg.xml",
    "kapi inspect src/fr.json | head -20",
    "kapi inspect --stats src/about.md --json",
  ],
};

export const martTools: Lab = {
  id: "mart-tools",
  series: "engine",
  position: 2,
  title: "Tools, flows and the demo provider",
  tagline: "One tool at a time, then a flow, with every prompt in the open.",
  summary:
    "A tool is one processing step over blocks; a flow composes tools; a provider is what a translate step talks to. This lab lists both, runs the built-in translate flow on the About page with the demo provider, prints the prompts a model would receive, and runs a check as a single tool.",
  sample: "mart",
  concepts: ["tool", "flow", "source → flow → sink", "provider", "prompts", "checks as tools"],
  docs: [DOCS.tools, DOCS.flows, DOCS.prompts, DOCS.checks],
  minutes: 6,
  chapters: [
    {
      id: "tools",
      title: "The tool registry",
      narration:
        "A tool is one processing step: it reads blocks and writes blocks. The registry groups them by what they do: translation, quality, analysis, text processing.",
      command: "kapi tools",
      expect: ["recycle", "placeholder-check"],
    },
    {
      id: "flows",
      title: "Flows compose tools",
      narration:
        "A flow is a named composition. The built-in translate flow is recycle, then translate, then the deterministic checks: reuse before AI, and verify what AI produced.",
      command: "kapi flows",
      expect: ["translate", "secure-translate"],
    },
    {
      id: "explain",
      title: "Where content enters and leaves",
      narration:
        "A run binds a source and a sink. --explain prints the binding without running anything: a file in, a file out, since this is an ad-hoc run with no project.",
      command: "kapi run translate -i src/about.md -o src/about.fr.md --target-lang fr --explain",
      expect: ["file(src/about.md) → file(src/about.fr.md)"],
    },
    {
      id: "run",
      title: "Run the flow",
      narration:
        "In the browser every provider is the demo stub: deterministic, keyless, and marked. The flow ran for real; only the model is illustrative.",
      command: "kapi run translate -i src/about.md -o src/about.fr.md --target-lang fr",
      expect: ["completed"],
      notice: ["completed"],
    },
    {
      id: "result",
      title: "The marked output",
      narration: "Every sentence the stub wrote has its marker, so nobody ships it by mistake.",
      command: "head -8 src/about.fr.md",
      expect: ["⟦fr⟧"],
      look: { file: "src/about.fr.md", view: "preview" },
    },
    {
      id: "prompts",
      title: "What reaches a model",
      narration:
        "exec runs one tool with nothing around it. --explain-prompts prints what the translate step sends: the task, the constraints, the block's place in the document, the text. Nothing is hidden.",
      command:
        "kapi exec translate src/about.md --target-lang de -o src/about.de.md --explain-prompts 2>&1 | head -36",
      expect: ["prompt:", "translate.single"],
      notice: ["constraint"],
    },
    {
      id: "check-tool",
      title: "Checks are tools too",
      narration:
        "The German catalog is missing a select; the placeholder check finds it. An exec reports and never fails a build; the gate that stops one is kapi check.",
      command: "kapi exec placeholder-check src/en.json --target src/de.json --target-lang de",
      expect: ["{provider, select}", "FAILS"],
    },
    {
      id: "json",
      title: "Every command prints JSON",
      narration:
        "--json prints the structured result and --jq filters it in place, which is what scripts and agents read.",
      command: "kapi inspect --stats src/en.json --json --jq .total.words",
      expect: ["215"],
    },
  ],
  tryNext: [
    "kapi run secure-translate -i src/about.md -o src/about.secure.md --target-lang fr --explain",
    "kapi tools schema recycle",
    "kapi exec term-extract --help",
  ],
};

const FR_DRAFT = `{
  "products": {
    "title": "Produits",
    "add_to_cart": "Ajouter au chariot"
  },
  "account": {
    "title": "Compte"
  },
  "checkout": {
    "pay_with": "Payer"
  }
}
`;

const PROMO = `# Spring sale

Leverage our seamless checkout and the KapiMart Copilot to sell more this
spring. Every order ships from one dashboard.
`;

export const martProject: Lab = {
  id: "mart-project",
  series: "engine",
  position: 3,
  title: "A project keeps its decisions",
  tagline: "Set up a project, give it memory and terms, and check a draft against them.",
  summary:
    "Ad hoc, nothing is kept between runs. A project keeps a content memory, a terms store and a record. This lab sets one up around KapiMart with kapi init, reads its context in, approved French pairs and the vocabulary, checks a returned draft against the terms, catches brand words in a new page, and runs the loop.",
  sample: "mart",
  concepts: [
    "kapi init",
    "kapi add",
    "store import",
    "content memory",
    "terms store",
    "term-check",
    "kapi up",
  ],
  docs: [DOCS.firstProject, DOCS.memory, DOCS.terms, DOCS.checks],
  minutes: 7,
  chapters: [
    {
      id: "init",
      title: "Set up a project",
      narration:
        "kapi init writes a kapi.yaml for the content it recognises. It found the Markdown; the catalog it leaves to you, because a JSON file could be anything.",
      command:
        "kapi init --name kapimart --target-locale fr --target-locale de --target-locale ja --agents none --no-rules-files",
      expect: ["Initialized kapi project"],
      look: { file: "kapi.yaml", view: "raw" },
    },
    {
      id: "add",
      title: "Claim the catalog",
      narration:
        "kapi add brings the catalog into the project and sets where its translations go. The template contains the locale, so fr.json, de.json and ja.json are its targets.",
      command: "kapi add src/en.json --target 'src/{lang}.json'",
      expect: ["Added src/en.json"],
      look: { file: "kapi.yaml", view: "raw" },
    },
    {
      id: "status",
      title: "Standing, derived from the files",
      narration:
        "kapi status derives each language's status from what is on disk: French complete, German two thirds, Japanese one third. No gate is declared yet, so nothing is withheld.",
      command: "kapi status",
      expect: ["fr", "ja", "not gated"],
    },
    {
      id: "import",
      title: "Read the context in",
      narration:
        "The context arrives as files under context/, in two kinds. The terms contain the product and payment names kept as written in every language, the shop words with their renderings, and the brand's forbidden words beside the word to use instead. The content memory contains approved French pairs from earlier work, in the memory's own form. One import reads both into the project's store.",
      command: "kapi store import ./context --yes",
      expect: ["14 concepts", "5 content-memory entries"],
    },
    {
      id: "memory",
      title: "What the memory contains",
      narration:
        "Approved pairs, source beside target. The recycle step reads these before any request to a provider, so a string the shop has already translated is never drafted again.",
      command: "kapi memory search cart",
      expect: ["Add to cart", "Ajouter au panier"],
    },
    {
      id: "context",
      title: "What a writer reads first",
      narration: "The brief for the catalog, from the terms just imported.",
      command: "kapi context src/en.json | head -10",
      expect: ['AI assistant, not "bot" or "Copilot"'],
    },
    {
      id: "draft",
      title: "Check a draft against the terms",
      narration:
        "A French draft someone sent back. The terminology check compares it with the terms: chariot where the terms have panier, and two payment brands that went missing.",
      files: [{ path: "src/fr-draft.json", content: FR_DRAFT }],
      command: "kapi exec term-check src/en.json --target src/fr-draft.json --target-lang fr",
      expect: ['required translation "panier" missing', "PayPal"],
      look: { file: "src/fr-draft.json", view: "raw" },
    },
    {
      id: "placeholder",
      title: "And to its placeholders",
      narration: "The draft also flattened a select. The placeholder check finds that.",
      command:
        "kapi exec placeholder-check src/en.json --target src/fr-draft.json --target-lang fr",
      expect: ["{provider, select}"],
    },
    {
      id: "promo",
      title: "The same words apply to prose",
      narration:
        "A new promo page uses three words the brand does not. The project's check fails on each and shows the replacement.",
      files: [{ path: "src/promo.md", content: PROMO }],
      command: "kapi check",
      exit: 3,
      expect: ["Copilot", "leverage"],
      notice: ["FAILS"],
      look: { file: "src/promo.md", view: "preview" },
    },
    {
      id: "fix",
      title: "Correct the page",
      narration: "One edit takes the house words.",
      command:
        "ksed -i 's/Leverage our seamless checkout and the KapiMart Copilot/Use the KapiMart checkout and the AI assistant/' src/promo.md",
    },
    {
      id: "pass",
      title: "The check passes",
      narration: "The page passes the project's checks. Exit 0 is what a build reads.",
      command: "kapi check",
      exit: 0,
      expect: ["PASS"],
    },
    {
      id: "up",
      title: "Run the loop",
      narration:
        "kapi up drafts the missing German and Japanese with the demo stub, after recycling what the catalogs and the memory already contain. Japanese waits for review on a failing check, for a person to look at.",
      command: "kapi up",
      expect: ["Ran flow"],
    },
    {
      id: "after",
      title: "Every language caught up",
      narration: "Three languages at 100%, one of them waiting for a person.",
      command: "kapi status",
      expect: ["100%"],
    },
  ],
  tryNext: [
    "kapi status --review --lang ja | head -10",
    "kapi context search panier",
    "kapi memory stats",
  ],
};

export const MART_LABS: Lab[] = [martFormats, martTools, martProject];
