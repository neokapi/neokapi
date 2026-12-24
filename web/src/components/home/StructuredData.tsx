import Head from "@docusaurus/Head";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import productLines from "../../../../packaging/product-lines.json";

// Schema.org JSON-LD for the home page. Makes the site legible to search
// engines (rich results) and to agents/crawlers that read structured metadata:
// what the project is, that it's free and open source, where the repo and docs
// live, and which platforms it runs on. Emitted only on the home page.
export default function StructuredData() {
  const { siteConfig } = useDocusaurusContext();
  const siteUrl = siteConfig.url + siteConfig.baseUrl.replace(/\/$/, "");
  const description =
    `${productLines.neokapi.line}. It reads documents, data and office files ` +
    "into one content model, runs checking and editing tools over them, and writes edits " +
    "back with each file's structure intact. Written in Go.";

  const graph = [
    {
      "@type": "SoftwareSourceCode",
      name: "neokapi",
      description,
      url: siteUrl,
      codeRepository: "https://github.com/neokapi/neokapi",
      programmingLanguage: "Go",
      license: "https://www.apache.org/licenses/LICENSE-2.0",
    },
    {
      "@type": "SoftwareApplication",
      name: "kapi",
      applicationCategory: "DeveloperApplication",
      operatingSystem: "macOS, Windows, Linux",
      description: `${productLines.kapi.line}. ${productLines.kapi.description}`,
      url: siteUrl,
      downloadUrl: "https://github.com/neokapi/neokapi/releases",
      softwareHelp: siteUrl,
      offers: { "@type": "Offer", price: "0", priceCurrency: "USD" },
    },
    {
      "@type": "WebSite",
      name: siteConfig.title,
      url: siteUrl,
      description,
    },
  ];

  const jsonLd = { "@context": "https://schema.org", "@graph": graph };

  return (
    <Head>
      <script type="application/ld+json">{JSON.stringify(jsonLd)}</script>
    </Head>
  );
}
