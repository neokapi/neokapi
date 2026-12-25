import { defineConfig } from "vite-plus";
import type { PluginOption } from "vite-plus";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import neokapi from "@neokapi/i18n-react/vite";
import qpsCatalog from "../../../scripts/vite-qps-catalog.mjs";
import neokapiI18nConfig from "./neokapi-i18n.config.json" with { type: "json" };

export default defineConfig({
  // neokapi() is an unplugin `.vite` adapter; its deeply-inferred return type
  // overflows TypeScript's instantiation-depth limit when compared against
  // vite-plus's (rolldown-based) UserConfig. Bounding it to vite's own
  // PluginOption keeps the plugin fully type-safe while stopping the recursion.
  plugins: [
    // componentMap stabilises i18n hashes for app-local wrapper components
    // that render text, mapping each to its rendered tag. Without it the
    // extractor warns, and a hash could shift once a mapping is added. It is
    // kept in neokapi-i18n.config.json so the extract CLI and this transform
    // hash identically. A map present on one side only makes those strings
    // unresolvable at runtime.
    neokapi({ mode: "runtime", componentMap: neokapiI18nConfig.componentMap }) as PluginOption,
    // public/translations/qps.json is build output: regenerated here (make kapi-desktop-qps).
    qpsCatalog("kapi-desktop-qps"),
    react(),
    tailwindcss(),
  ],
  build: {
    outDir: "dist",
    // The license texts of the packages in the bundle. Settings shows them
    // (LicensesDialog) with those of the Go libraries, which
    // scripts/desktop-licenses.sh writes beside this file.
    license: { fileName: "licenses/packages.md" },
    // The entry chunk is 3,684 kB minified (1,134 kB gzip), measured
    // 2026-11-22. The app loads it from the assets embedded in the binary, so
    // its size costs no download, and the 500 kB default warned on every
    // build. The limit sits just above it, so a regression of more than about
    // 100 kB warns. If start-up parsing becomes slow, lazy-load the pages in
    // ViewSwitch.tsx, which imports every page eagerly.
    chunkSizeWarningLimit: 3800,
    rolldownOptions: {
      output: {
        // The Wails runtime and the generated bindings share one chunk. Left
        // to the default splitting, the runtime's modules land in two chunks
        // that import each other, and the bindings chunk reads a runtime
        // binding at load time before the other chunk has assigned it. The
        // load fails, the lazy import in useApi swallows it, and every backend
        // call returns null: the app renders with empty lists and no error.
        codeSplitting: {
          groups: [{ name: "wails", test: /@wailsio\/runtime|\/bindings\// }],
        },
      },
    },
  },
  server: {
    // Bind IPv4 loopback explicitly. "localhost" resolves to IPv6 (::1) on
    // macOS, but the Wails v3 dev asset proxy dials IPv4 (tcp4 127.0.0.1),
    // so without this the proxy gets "connection refused" and the dev window
    // stays blank.
    host: "127.0.0.1",
    port: 5174,
    strictPort: true,
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/__tests__/setup.ts"],
    exclude: ["dist/**", "storybook-static/**", "node_modules/**"],
  },
  lint: {
    ignorePatterns: [
      "dist/**",
      "bindings/**",
      "storybook-static/**",
      "public/translations/**",
      "i18n/**",
    ],
    options: {
      typeAware: true,
      typeCheck: false,
    },
  },
  fmt: {
    singleQuote: false,
    ignorePatterns: [
      "dist/**",
      "bindings/**",
      "storybook-static/**",
      "public/translations/**",
      "i18n/**",
    ],
  },
});
