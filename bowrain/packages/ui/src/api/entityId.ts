/**
 * An id for an entity the client creates. crypto.randomUUID exists only on a
 * secure origin, and a self-hosted server can answer on plain HTTP.
 */
export function newEntityId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}
