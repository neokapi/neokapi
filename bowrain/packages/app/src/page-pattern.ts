// What analytics are told of the page a person is on: its pattern, and nothing
// of what it shows. `routes/index.test.ts` reads the route table, and fails when
// a route has a word that is missing here.

/** The first part of the path of each page outside a workspace. */
const OUTSIDE = new Set([
  "account",
  "claim",
  "device",
  "github",
  "join",
  "pricing",
  "settings",
  "signin",
  "welcome",
]);

/** Every other part of a path that is a word of the app. */
const WORDS = new Set(
  (
    "activity applies archived assistant at audit-log authorized automations billing changes " +
    "compliance confirm-email connections content context dashboard delete deleted explorer governance " +
    "languages led-to memory p passkey pay people pinned pre-process pricing read review roles rules runs s " +
    "scan session-ended settings setup tasks terms translate user-settings verify voice"
  ).split(" "),
);

/**
 * The pattern of the page at `path`: `/$workspace/p/*\/s/*\/review` for the
 * review of a project. A part that is no word of the app is left out, whatever
 * it is. It can be the address of a workspace, which is the handle of a person
 * for their own one, an id, a branch, or the name of a voice.
 */
export function pagePattern(path: string): string {
  const [, first, ...rest] = path.split("/");
  if (!first) return path;
  return [
    "",
    OUTSIDE.has(first) ? first : "$workspace",
    ...rest.map((part) => (part === "" || WORDS.has(part) ? part : "*")),
  ].join("/");
}
