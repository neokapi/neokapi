/**
 * The facts of the company that the legal pages show. Every page and the
 * publishing check take them from here.
 */
export const COMPANY = {
  name: "Skissefabrikken AS",
  address: "Jensmessveien 2B, 0376 Oslo, Norway",
  email: "hello@bowrain.cloud",
  /**
   * The number in the Norwegian Register of Business Enterprises. The law
   * requires it on the pages (ehandelsloven § 8), so the production build stops
   * while it is empty. See vite-plugin.ts.
   */
  organisationNumber: "933 568 326",
};

/**
 * The date of the texts. Change it with every change of terms.md or privacy.md, and with it
 * CloudTerms in bowrain/server/terms.go: the server records which version somebody accepts.
 */
export const VERSION = "2 January 2027";

/** What a business that paid less can claim at most. See section 15 of the terms. */
export const LIABILITY_FLOOR = "$100";
