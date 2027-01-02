import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource-variable/fraunces";
import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";
import "./index.css";
import { initTheme } from "./theme";
import { forwardCampaign } from "./appLinks";
import { legalFile } from "./legalPath";
import App from "./App";

const legal = legalFile(window.location.pathname, import.meta.env.BASE_URL);
if (legal) {
  window.location.replace(legal + window.location.search + window.location.hash);
} else {
  initTheme();
  forwardCampaign();

  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}
