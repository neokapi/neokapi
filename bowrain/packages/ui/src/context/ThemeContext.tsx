import { createContext, useContext, useState, useEffect, useCallback, type ReactNode } from "react";

export type Theme = "dark" | "light" | "system";

interface ThemeContextValue {
  theme: Theme;
  setTheme: (theme: Theme) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

const VALID_THEMES: Theme[] = ["dark", "light", "system"];
const STORAGE_KEY = "neokapi-theme";
const COOKIE_NAME = "neokapi-theme";
const COOKIE_MAX_AGE = 365 * 24 * 60 * 60; // 1 year in seconds

function isValidTheme(value: string): value is Theme {
  return VALID_THEMES.includes(value as Theme);
}

function migrateTheme(stored: string): Theme {
  if (isValidTheme(stored)) return stored;
  return "system";
}

/**
 * Compute the cookie Domain attribute so the theme cookie is shared across
 * subdomains (e.g. bowrain.mymac ↔ auth.bowrain.mymac). Returns undefined
 * for localhost / IP addresses where a domain attribute is not useful.
 */
export function getCookieDomain(): string | undefined {
  const host = window.location.hostname;
  if (host === "localhost" || /^\d+\.\d+\.\d+\.\d+$/.test(host) || host === "[::1]") {
    return undefined;
  }
  const parts = host.split(".");
  if (parts.length < 2) return undefined;
  return "." + parts.slice(-2).join(".");
}

export function getThemeCookie(): string | null {
  const match = document.cookie.match(new RegExp(`(?:^|;\\s*)${COOKIE_NAME}=([^;]*)`));
  return match ? decodeURIComponent(match[1]) : null;
}

export function setThemeCookie(value: string): void {
  const domain = getCookieDomain();
  const secure = window.location.protocol === "https:";
  let cookie = `${COOKIE_NAME}=${encodeURIComponent(value)};path=/;max-age=${COOKIE_MAX_AGE};samesite=lax`;
  if (domain) cookie += `;domain=${domain}`;
  if (secure) cookie += ";secure";
  document.cookie = cookie;
}

/** The theme that somebody chose earlier, or null. */
function storedTheme(): Theme | null {
  const raw = getThemeCookie() ?? localStorage.getItem(STORAGE_KEY);
  return raw ? migrateTheme(raw) : null;
}

function storeTheme(theme: Theme): void {
  localStorage.setItem(STORAGE_KEY, theme);
  setThemeCookie(theme);
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setThemeState] = useState<Theme>(() => storedTheme() ?? "system");

  const setTheme = useCallback((t: Theme) => {
    setThemeState(t);
    storeTheme(t);
  }, []);

  useEffect(() => {
    // A choice can be in one of the two stores only, such as the cookie on a
    // first visit to another subdomain. Without a choice nothing is stored: a
    // browser may keep a preference without consent only after a person set it.
    const chosen = storedTheme();
    if (chosen) storeTheme(chosen);
  }, []);

  useEffect(() => {
    const applyTheme = () => {
      let isDark: boolean;
      if (theme === "system") {
        isDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
      } else {
        isDark = theme === "dark";
      }
      document.documentElement.classList.toggle("dark", isDark);
      document.documentElement.style.colorScheme = isDark ? "dark" : "light";
    };

    applyTheme();

    if (theme === "system") {
      const mq = window.matchMedia("(prefers-color-scheme: dark)");
      mq.addEventListener("change", applyTheme);
      return () => mq.removeEventListener("change", applyTheme);
    }
  }, [theme]);

  return <ThemeContext value={{ theme, setTheme }}>{children}</ThemeContext>;
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) throw new Error("useTheme must be used within ThemeProvider");
  return ctx;
}
