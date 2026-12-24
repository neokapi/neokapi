import { Button, cn, useIsMobile } from "@neokapi/ui-primitives";
import { useState, useEffect, useCallback } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { X, Monitor } from "./icons";

interface OpenInDesktopProps {
  /** The address of the page the app opens, on the server that serves it. */
  page: string;
  className?: string;
}

const DISMISSED_KEY = "bowrain-open-in-desktop-dismissed";

function detectOS(): "Mac" | "Windows" | "Linux" | "unknown" {
  const ua = navigator.userAgent;
  if (/Mac/.test(ua)) return "Mac";
  if (/Win/.test(ua)) return "Windows";
  if (/Linux/.test(ua)) return "Linux";
  return "unknown";
}

/** The banner's sentences, whole for each system it names. */
function wordsFor(os: ReturnType<typeof detectOS>) {
  switch (os) {
    case "Mac":
      return {
        offer: t("Open this page in the desktop app for Mac."),
        open: t("Open in Bowrain for Mac"),
        download: t("Download for Mac"),
      };
    case "Windows":
      return {
        offer: t("Open this page in the desktop app for Windows."),
        open: t("Open in Bowrain for Windows"),
        download: t("Download for Windows"),
      };
    case "Linux":
      return {
        offer: t("Open this page in the desktop app for Linux."),
        open: t("Open in Bowrain for Linux"),
        download: t("Download for Linux"),
      };
    default:
      return {
        offer: t("Open this page in the desktop app."),
        open: t("Open in Bowrain"),
        download: t("Download"),
      };
  }
}

/**
 * Offers to open the page in Bowrain Desktop, which opens the same address. The
 * address can hold the words of a sentence, so it stays out of the markup, which
 * a session recording stores.
 */
export function OpenInDesktop({ page, className }: OpenInDesktopProps) {
  const isMobile = useIsMobile();
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(DISMISSED_KEY) === "true";
    } catch {
      return false;
    }
  });
  const [showFallback, setShowFallback] = useState(false);

  const words = wordsFor(detectOS());
  const deepLink = `bowrain:${page}`;

  const handleOpen = useCallback(() => {
    setShowFallback(false);

    // Try opening via deep link.
    window.location.href = deepLink;

    // If the app is installed, the window will blur as the OS switches to it.
    // If not, nothing visible happens and we show a download fallback.
    const timer = setTimeout(() => {
      setShowFallback(true);
    }, 1500);

    const onBlur = () => {
      clearTimeout(timer);
      window.removeEventListener("blur", onBlur);
    };
    window.addEventListener("blur", onBlur);

    return () => {
      clearTimeout(timer);
      window.removeEventListener("blur", onBlur);
    };
  }, [deepLink]);

  const handleDismiss = useCallback(() => {
    setDismissed(true);
    try {
      localStorage.setItem(DISMISSED_KEY, "true");
    } catch {
      // localStorage unavailable
    }
  }, []);

  // Reset the fallback when the page changes.
  useEffect(() => {
    setShowFallback(false);
  }, [page]);

  if (dismissed || isMobile) return null;

  return (
    <div
      className={cn(
        "mb-4 flex items-center justify-between rounded-lg border border-border bg-muted/50 px-4 py-3",
        className,
      )}
      data-testid="open-in-desktop-banner"
    >
      <div className="flex items-center gap-3">
        <Monitor className="w-5 h-5 text-muted-foreground" />
        <div>
          <p className="text-sm font-medium">Open in Bowrain Desktop</p>
          <p
            className="text-xs text-muted-foreground"
            data-testid={showFallback ? "editor-desktop-not-found" : undefined}
          >
            {showFallback ? t("Bowrain Desktop not found.") : words.offer}
          </p>
        </div>
      </div>
      <div className="flex items-center gap-2">
        {showFallback ? (
          <Button variant="outline" size="sm" asChild>
            <a
              href="https://bowrain.dev/download"
              target="_blank"
              rel="noopener noreferrer"
              data-testid="editor-desktop-download-link"
            >
              {words.download}
            </a>
          </Button>
        ) : (
          <Button
            variant="outline"
            size="sm"
            onClick={handleOpen}
            data-testid="open-in-desktop-btn"
          >
            {words.open}
          </Button>
        )}
        <button
          onClick={handleDismiss}
          className="p-1 rounded hover:bg-muted text-muted-foreground"
          aria-label="Dismiss"
          data-testid="dismiss-open-in-desktop"
        >
          <X className="w-4 h-4" />
        </button>
      </div>
    </div>
  );
}
