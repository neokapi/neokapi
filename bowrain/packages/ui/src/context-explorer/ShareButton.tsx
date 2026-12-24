// Copy link and Share for one Explore page. The link is the page's canonical
// address (exploreLink): the workspace's explorer with the project and the
// node, and nothing else from the current URL, so a filter or a zoom the
// reader set does not travel with it. The mobile app opens the same address.
import { useEffect, useState } from "react";
import { exploreLink } from "@neokapi/context-explorer";
import type { RelationSubject } from "@neokapi/context-explorer";
import { Button } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Check, Link as LinkIcon, Share2 } from "lucide-react";
import { serverOrigin } from "../serverOrigin";

export interface ShareButtonProps {
  workspace: string;
  projectId: string;
  target: Pick<RelationSubject, "kind" | "id">;
  /** The page's title, offered to the system share sheet. */
  title?: string;
}

export function ShareButton({ workspace, projectId, target, title }: ShareButtonProps) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const id = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(id);
  }, [copied]);
  const url = exploreLink(serverOrigin(), { workspace, project: projectId, node: target });
  const canShare = typeof navigator !== "undefined" && typeof navigator.share === "function";

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  const share = async () => {
    try {
      await navigator.share({ url, title });
    } catch {
      // Dismissing the share sheet rejects; nothing was sent.
    }
  };

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        onClick={() => void copy()}
        data-testid="explore-copy-link"
        aria-live="polite"
      >
        {copied ? (
          <Check className="size-3.5" aria-hidden />
        ) : (
          <LinkIcon className="size-3.5" aria-hidden />
        )}
        {copied ? t("Link copied") : t("Copy link")}
      </Button>
      {canShare && (
        <Button
          variant="outline"
          size="sm"
          onClick={() => void share()}
          data-testid="explore-share"
        >
          <Share2 className="size-3.5" aria-hidden />
          {t("Share")}
        </Button>
      )}
    </>
  );
}
