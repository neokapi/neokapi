import { describe, expect, it } from "vite-plus/test";

import {
  cloudServerUrl,
  currentServer,
  deepLinkVerdict,
  defaultServer,
  localServerUrl,
  normalizeServerUrl,
  optionServer,
  serverChoiceKey,
  serverChoiceToStore,
  serverHost,
  serverOption,
  storedServerChoice,
} from "../src/index.ts";

describe("serverOption", () => {
  it("selects Bowrain Cloud for its URL in every build", () => {
    expect(serverOption(cloudServerUrl, false)).toBe("cloud");
    expect(serverOption(cloudServerUrl, true)).toBe("cloud");
  });

  it("offers the local stack only in a development build", () => {
    expect(serverOption(localServerUrl, true)).toBe("local");
    expect(serverOption(localServerUrl, false)).toBe("custom");
  });

  it("selects the custom row for any other server", () => {
    expect(serverOption("https://bowrain.example.com", true)).toBe("custom");
  });

  it("maps the fixed rows back to their servers", () => {
    expect(optionServer("cloud")).toBe("https://app.bowrain.cloud");
    expect(optionServer("local")).toBe("http://localhost:8080");
  });
});

describe("normalizeServerUrl", () => {
  it.each([
    ["https://app.bowrain.cloud", "https://app.bowrain.cloud"],
    ["  https://app.bowrain.cloud/  ", "https://app.bowrain.cloud"],
    ["bowrain.example.com", "https://bowrain.example.com"],
    ["  bowrain.example.com/ ", "https://bowrain.example.com"],
    ["http://localhost:8080", "http://localhost:8080"],
    ["HTTP://localhost:8080//", "http://localhost:8080"],
    ["HTTP://10.0.2.2:8080/", "http://10.0.2.2:8080"],
    ["https://example.com/bowrain/", "https://example.com/bowrain"],
    ["https://bowrain.example.com/base", "https://bowrain.example.com/base"],
  ])("reads %j as %j", (input, want) => {
    expect(normalizeServerUrl(input)).toBe(want);
  });

  it.each([
    "",
    "   ",
    "ftp://example.com",
    "bowrain://auth",
    "https://",
    "https://user@host",
    "https://:80",
  ])("refuses %j", (input) => {
    expect(normalizeServerUrl(input)).toBeNull();
  });

  it("shows a server by its host", () => {
    expect(serverHost("https://app.bowrain.cloud")).toBe("app.bowrain.cloud");
    expect(serverHost("http://localhost:8080/x")).toBe("localhost:8080");
  });
});

describe("defaultServer", () => {
  it("takes the configured default, which a self-hosting organisation can set", () => {
    expect(defaultServer("https://bowrain.acme.example/")).toBe("https://bowrain.acme.example");
  });

  it("falls back to Bowrain Cloud when there is no usable default", () => {
    expect(defaultServer(undefined)).toBe(cloudServerUrl);
    expect(defaultServer(null)).toBe(cloudServerUrl);
    expect(defaultServer("")).toBe(cloudServerUrl);
    expect(defaultServer("not a url at all")).toBe(cloudServerUrl);
  });
});

describe("the remembered choice", () => {
  it("is kept under one key in every app", () => {
    expect(serverChoiceKey).toBe("bowrain.server");
  });

  it("is stored canonical, and never when it is the default", () => {
    expect(serverChoiceToStore("bowrain.example.com", cloudServerUrl)).toBe(
      "https://bowrain.example.com",
    );
    expect(serverChoiceToStore(cloudServerUrl, cloudServerUrl)).toBeNull();
    expect(serverChoiceToStore(`${cloudServerUrl}/`, cloudServerUrl)).toBeNull();
    expect(serverChoiceToStore(null, cloudServerUrl)).toBeNull();
    expect(serverChoiceToStore("ftp://nope", cloudServerUrl)).toBeNull();
  });

  it("reads back as a canonical URL, ignoring a stored value that is not one", () => {
    expect(storedServerChoice("https://bowrain.example.com/")).toBe("https://bowrain.example.com");
    expect(storedServerChoice("ftp://nope")).toBeNull();
    expect(storedServerChoice(null)).toBeNull();
    expect(storedServerChoice(undefined)).toBeNull();
  });

  it("is the server the next sign-in uses, and the default until one is chosen", () => {
    expect(currentServer(null, cloudServerUrl)).toBe(cloudServerUrl);
    expect(currentServer("https://bowrain.example.com", cloudServerUrl)).toBe(
      "https://bowrain.example.com",
    );
  });
});

describe("deepLinkVerdict", () => {
  const known = {
    defaultUrl: "https://bowrain.corp.example",
    chosen: "https://bowrain.chosen.example",
    dev: false,
  };

  it.each([
    ["https://app.bowrain.cloud/ws/a/projects/p1", "https://app.bowrain.cloud"],
    ["https://bowrain.corp.example", "https://bowrain.corp.example"],
    ["https://bowrain.chosen.example/x", "https://bowrain.chosen.example"],
  ])("switches at once to the known server in %j", (raw, url) => {
    expect(deepLinkVerdict(raw, known)).toEqual({ verdict: "switch", url });
  });

  it("switches to the local stack only in a development build", () => {
    expect(deepLinkVerdict("http://localhost:8080", { ...known, dev: true }).verdict).toBe(
      "switch",
    );
    expect(deepLinkVerdict("http://localhost:8080", known).verdict).toBe("refuse");
  });

  it("asks before an https server the app does not know", () => {
    expect(deepLinkVerdict("https://evil.example/ws/a/projects/p1", known)).toEqual({
      verdict: "confirm",
      url: "https://evil.example",
    });
    expect(deepLinkVerdict("http://localhost:3000", { ...known, dev: true }).verdict).toBe(
      "confirm",
    );
  });

  it.each([
    "http://evil.example",
    "http://10.0.0.5:8080",
    "https://user:pw@app.bowrain.cloud",
    "ftp://app.bowrain.cloud",
    "javascript:alert(1)",
    "not a url",
    "",
  ])("refuses %j", (raw) => {
    expect(deepLinkVerdict(raw, { ...known, dev: true })).toEqual({ verdict: "refuse", url: null });
  });
});
