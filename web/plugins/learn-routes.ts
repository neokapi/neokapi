/**
 * One page per learning lab.
 *
 * The curriculum (packages/kapi-learn/src/curriculum) is data: a list of labs
 * with stable ids. This plugin gives each its own route, /learn/<id> or, for
 * an engine explorer, /framework/explorers/<id>, served by the LabPage
 * component with the id as a prop, so a lab has a page of its own to link to,
 * with a title and a description the crawler and a shared link preview can
 * read. The two indexes are an ordinary page under src/pages/learn and the doc
 * docs/framework/explorers.mdx.
 *
 * Loaded through Docusaurus's TypeScript plugin support, so it imports the
 * curriculum's source directly; a lab added to the curriculum is a page on the
 * next build, with nothing to register here.
 */

import type { LoadContext, Plugin } from "@docusaurus/types";
import { LABS, labPath } from "@neokapi/kapi-learn/curriculum";

export default function learnRoutesPlugin(context: LoadContext): Plugin<undefined> {
  // A route is registered under the site's base URL: "/" in production, a
  // /web/prs/<N>/… slot for a pull request preview. Links and pages written
  // under src/ get the prefix from Docusaurus; a plugin's route states it.
  const base = context.baseUrl.replace(/\/$/, "");
  return {
    name: "neokapi-learn-routes",

    async contentLoaded({ actions }) {
      for (const lab of LABS) {
        actions.addRoute({
          path: `${base}${labPath(lab)}`,
          component: "@site/src/components/Learn/LabPage",
          exact: true,
          props: { labId: lab.id },
        });
      }
    },
  };
}
