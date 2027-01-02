import { describe, expect, it } from "vite-plus/test";
import { safeNext, safeReturnTo } from "./safe-return";

const ownPaths = ["/", "/acme", "/join/some-code?plan=team", "/signin/passkey?next=%2Fwelcome"];
const appAddresses = [
  "bowrain://auth/callback?code=abc&state=app-state",
  "http://127.0.0.1:54321/callback?code=abc&state=s",
  "http://localhost:54321/callback?token=abc",
];
const foreign = [
  undefined,
  "",
  "acme",
  "#signed-in",
  "javascript:alert(1)",
  "javascript://localhost/%0aalert(1)",
  "JavaScript://127.0.0.1/%0aalert(1)",
  " javascript:alert(1)",
  "java\tscript:alert(1)",
  "data:text/html,<script>alert(1)</script>",
  "data://localhost/x",
  "https://localhost",
  "https://localhost:54321/callback",
  "https://evil.example/",
  "http://evil.example/",
  "http://localhost.evil.example/",
  "http://localhost@evil.example/",
  "http://user@localhost/",
  "bowrain://user@auth/callback",
  "//evil.example",
  "/\\evil.example",
  "/\t/evil.example",
  "/@evil.example",
];

describe("the address after a sign-in", () => {
  it.each(ownPaths)("can be the path %s", (path) => {
    expect(safeReturnTo(path)).toBe(path);
    expect(safeNext(path)).toBe(path);
  });
  it.each(appAddresses)("can be an app's, from the server only: %s", (address) => {
    expect(safeNext(address)).toBe(address);
    expect(safeReturnTo(address)).toBeNull();
  });
  it.each(foreign)("cannot be %j", (address) => {
    expect(safeNext(address)).toBeNull();
    expect(safeReturnTo(address)).toBeNull();
  });
});
