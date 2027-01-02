import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource-variable/fraunces";
import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";
import "./index.css";
import "./legal.css";
import { initTheme } from "./theme";
import { forwardCampaign } from "./appLinks";
import { Footer } from "./components/Footer";
import { Nav } from "./components/Nav";

// terms.html and privacy.html contain their text already (legal/vite-plugin.ts).
// This adds the bar at the top and the footer of the site around it.

initTheme();
forwardCampaign();

createRoot(document.getElementById("nav")!).render(
  <StrictMode>
    <Nav home={import.meta.env.BASE_URL} />
  </StrictMode>,
);
createRoot(document.getElementById("footer")!).render(
  <StrictMode>
    <Footer />
  </StrictMode>,
);
