import { describe, it, expect } from "vite-plus/test";
import { cloudServerUrl, currentServer, localServerUrl } from "@neokapi/bowrain-client";
import { loadServerChoice, saveServerChoice } from "./serverChoice";

function memoryStorage() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
    size: () => m.size,
  };
}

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
