/**
 * Metro adapter: the transform for React Native and Expo applications.
 *
 * Usage, in `metro.config.js`:
 *
 *     const { getDefaultConfig } = require("expo/metro-config");
 *     const { withNeokapi } = require("@neokapi/i18n-react/metro");
 *
 *     module.exports = withNeokapi(getDefaultConfig(__dirname));
 *
 * Metro has no plugin hooks of the kind the other adapters use. It runs one
 * Babel transformer per file, named by `transformer.babelTransformerPath`, in
 * worker processes. `withNeokapi` puts `metro-transformer.ts` in that place and
 * hands it the transformer it replaced, which it calls on the rewritten source.
 * The options travel to the workers in an environment variable, which a
 * worker inherits from the process that loaded this config.
 *
 * Only runtime mode is offered. An application on a phone carries every
 * language it ships and chooses one on the device, and an update can bring a
 * new dictionary without a new build, so nothing is inlined.
 */

import { dirname, extname, join, sep } from "node:path";
import { fileURLToPath } from "node:url";

import type { PluginOptions } from "../types.ts";

/** The environment variable that carries the settings to Metro's workers. */
export const METRO_SETTINGS_ENV = "NEOKAPI_I18N_METRO";

/** The options the Metro adapter takes. The mode is always `runtime`. */
export type MetroOptions = Pick<
  PluginOptions,
  "componentMap" | "rules" | "communityManifestDir" | "warningsAsErrors"
>;

/** What `withNeokapi` hands the transformer. */
export interface MetroSettings {
  /** The Babel transformer the config named before, which does the rest. */
  upstream: string;
  /** The project root; only files below it, outside node_modules, are rewritten. */
  projectRoot: string;
  options: MetroOptions;
}

/** The parts of a Metro config this adapter reads and writes. */
export interface MetroConfigLike {
  projectRoot?: string;
  transformer?: { babelTransformerPath?: string; [key: string]: unknown };
  resolver?: { resolveRequest?: ResolveRequest | null; [key: string]: unknown };
  [key: string]: unknown;
}

interface ResolutionContext {
  originModulePath: string;
  resolveRequest: ResolveRequest;
  [key: string]: unknown;
}

type ResolveRequest = (
  context: ResolutionContext,
  moduleName: string,
  platform: string | null,
) => unknown;

const here = fileURLToPath(import.meta.url);
// src/plugin/metro.ts and dist/plugin/metro.js both sit two levels below the
// package root, and the transformer sits beside each with the same extension.
const transformerPath = join(dirname(here), `metro-transformer${extname(here)}`);
const packageRoot = dirname(dirname(dirname(here)));

/**
 * Returns `config` with the transform in front of its Babel transformer.
 *
 * It also makes this package's runtime render with the application's React.
 * Inside a workspace, a package linked from source resolves `react` from its
 * own dependencies, and React Native pins React to one exact version, so the
 * two copies would differ and the runtime's hooks would fail on the first
 * render. `react` imported from this package resolves from the project root.
 */
export function withNeokapi<T extends MetroConfigLike>(config: T, options: MetroOptions = {}): T {
  const upstream = config.transformer?.babelTransformerPath;
  if (!upstream) {
    throw new Error(
      "withNeokapi: the config names no transformer.babelTransformerPath. Pass the config " +
        "that expo/metro-config's or @react-native/metro-config's getDefaultConfig returns.",
    );
  }
  const projectRoot = config.projectRoot ?? process.cwd();
  const settings: MetroSettings = { upstream, projectRoot, options };
  process.env[METRO_SETTINGS_ENV] = JSON.stringify(settings);

  const previous = config.resolver?.resolveRequest ?? null;
  const resolveRequest: ResolveRequest = (context, moduleName, platform) => {
    const resolve = previous ?? context.resolveRequest;
    const fromHere = context.originModulePath.startsWith(packageRoot + sep);
    if (fromHere && (moduleName === "react" || moduleName.startsWith("react/"))) {
      const fromApp = { ...context, originModulePath: join(projectRoot, "package.json") };
      return resolve(fromApp, moduleName, platform);
    }
    return resolve(context, moduleName, platform);
  };

  return {
    ...config,
    transformer: { ...config.transformer, babelTransformerPath: transformerPath },
    resolver: { ...config.resolver, resolveRequest },
  };
}

export default withNeokapi;
