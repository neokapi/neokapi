import { describe, it, expect } from "vite-plus/test";
import {
  cloudServerUrl,
  currentServer,
  deepLinkVerdict,
  defaultServer,
  loadServerChoice,
  localServerUrl,
  normalizeServerUrl,
  optionServer,
  saveServerChoice,
  serverHost,
  serverOption,
} from "./serverChoice";

function memoryStorage() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
    size: () => m.size,
  };
}

describe("serverOption", () => {
  it("maps Bowrain Cloud, the local stack and anything else to their rows", () => {
    expect(serverOption(cloudServerUrl, false)).toBe("cloud");
    expect(serverOption(localServerUrl, true)).toBe("local");
    expect(serverOption("https://bowrain.example.com", true)).toBe("custom");
  });

  it("offers the local stack only in development builds", () => {
    expect(serverOption(localServerUrl, false)).toBe("custom");
  });

  it("names the server each fixed row stands for", () => {
    expect(optionServer("cloud")).toBe("https://app.bowrain.cloud");
    expect(optionServer("local")).toBe("http://localhost:8080");
  });
});

describe("normalizeServerUrl", () => {
  it.each([
    ["  bowrain.example.com/ ", "https://bowrain.example.com"],
    ["HTTP://localhost:8080//", "http://localhost:8080"],
    ["https://bowrain.example.com/base", "https://bowrain.example.com/base"],
  ])("makes %j canonical", (input, want) => {
    expect(normalizeServerUrl(input)).toBe(want);
  });

  it.each(["", "   ", "ftp://example.com", "https://", "https://user@host", "https://:80"])(
    "refuses %j",
    (input) => {
      expect(normalizeServerUrl(input)).toBeNull();
    },
  );

  it("shows the host alone", () => {
    expect(serverHost("http://localhost:8080/x")).toBe("localhost:8080");
  });
});

describe("defaultServer", () => {
  it("takes the backend's default, which a self-hosting organisation can set", () => {
    expect(defaultServer("https://bowrain.acme.example/")).toBe("https://bowrain.acme.example");
  });

  it("falls back to Bowrain Cloud when the backend has no usable default", () => {
    expect(defaultServer(undefined)).toBe(cloudServerUrl);
    expect(defaultServer("")).toBe(cloudServerUrl);
    expect(defaultServer("not a url at all")).toBe(cloudServerUrl);
  });
});

describe("the remembered choice", () => {
  it("is the server the next sign-in uses, and the default until one is chosen", () => {
    const store = memoryStorage();
    expect(currentServer(loadServerChoice(store), cloudServerUrl)).toBe(cloudServerUrl);

    saveServerChoice("bowrain.example.com", cloudServerUrl, store);

    expect(currentServer(loadServerChoice(store), cloudServerUrl)).toBe(
      "https://bowrain.example.com",
    );
  });

  it("never stores the default, so a changed default reaches the person", () => {
    const store = memoryStorage();
    saveServerChoice(localServerUrl, cloudServerUrl, store);
    saveServerChoice(cloudServerUrl, cloudServerUrl, store);

    expect(store.size()).toBe(0);
    expect(loadServerChoice(store)).toBeNull();
  });

  it("forgets the choice on null and ignores a stored value that is not a URL", () => {
    const store = memoryStorage();
    saveServerChoice("https://bowrain.example.com", cloudServerUrl, store);
    saveServerChoice(null, cloudServerUrl, store);
    expect(loadServerChoice(store)).toBeNull();

    store.setItem("bowrain.server", "ftp://nope");
    expect(loadServerChoice(store)).toBeNull();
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
