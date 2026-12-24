// Reads what an analytics or error-reporting library sends, for a test that
// stands in for the network.
import { gunzipSync } from "node:zlib";

/** The body of a request as text, unpacked. */
export async function bodyOf(body: unknown): Promise<string> {
  if (body == null) return "";
  if (typeof body === "string") return unwrapped(body);
  const bytes = Buffer.from(await new Response(body as BodyInit).arrayBuffer());
  return unwrapped((bytes[0] === 0x1f ? gunzipSync(bytes) : bytes).toString("utf8"));
}

/** posthog-js sends some requests with the JSON in base64, alone or in a form. */
function unwrapped(body: string): string {
  const json = new URLSearchParams(body).get("data") ?? body;
  return json.startsWith("ey") ? Buffer.from(json, "base64").toString("utf8") : body;
}

/** The text with each percent escape decoded, however often it was encoded. */
export function decoded(text: string): string {
  for (let i = 0; i < 3; i++) {
    text = text.replace(/(?:%[0-9a-f]{2})+/giu, (escaped) => {
      try {
        return decodeURIComponent(escaped);
      } catch {
        return escaped;
      }
    });
  }
  return text;
}
