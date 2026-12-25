import { fireEvent, render, waitFor } from "./testUtils";
import { describe, it, expect } from "vite-plus/test";
import { SettingsPage } from "../components/SettingsPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { placeTabs } from "../lib/places";

describe("the app's settings", () => {
  it("draw a page for every tab the place offers", async () => {
    for (const { id } of placeTabs("settings", null)) {
      const { container, unmount } = render(
        <ErrorProvider>
          <SettingsPage section={id as never} theme="light" uiLanguage="en" />
        </ErrorProvider>,
      );
      await waitFor(() => expect(container.querySelector("h1"), id).not.toBeNull());
      unmount();
    }
  });

  it("open the license texts from General", async () => {
    const { getByRole, findByRole } = render(
      <ErrorProvider>
        <SettingsPage section="general" theme="light" uiLanguage="en" />
      </ErrorProvider>,
    );
    fireEvent.click(getByRole("button", { name: "Show licenses" }));
    await findByRole("dialog", { name: "Licenses" });
  });
});
