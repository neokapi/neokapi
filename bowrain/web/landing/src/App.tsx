import { Nav } from "./components/Nav";
import { Hero } from "./components/Hero";
import { Loop } from "./components/Loop";
import { Apps } from "./components/Apps";
import { Sources } from "./components/Sources";
import { OpenSource } from "./components/OpenSource";
import { Plans } from "./components/Plans";
import { Footer } from "./components/Footer";
import { useLinkedSection } from "./useLinkedSection";

// The page shows a marked-up document, follows one of its sentences through the
// loop, and then answers where it runs, what it connects to and what it costs.
// Keep section IDs stable for navigation and attribution.
function App() {
  useLinkedSection();

  return (
    <div className="min-h-screen bg-background text-foreground">
      <Nav />
      <main>
        <Hero />
        <Loop />
        <Apps />
        <Sources />
        <OpenSource />
        <Plans />
      </main>
      <Footer />
    </div>
  );
}

export default App;
