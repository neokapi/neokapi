import { useEffect, useState } from "react";
import { lazyRouteComponent, type RouteComponent } from "@tanstack/react-router";
import { t } from "@neokapi/i18n-react/runtime";
import { ConfirmDialog, ErrorNotice } from "@neokapi/ui";
import { reloadForCurrentBuild, sendEdits } from "../reload";

/**
 * Shown in place of a page whose code did not load. It reloads the browser page
 * when that is safe, and otherwise shows a notice with a button that reloads it.
 */
function CodeMissing({ error }: { error: unknown }) {
  const [notice, setNotice] = useState(false);
  const [asking, setAsking] = useState(false);

  useEffect(() => {
    let shown = true;
    void reloadForCurrentBuild().then((outcome) => {
      if (!shown || outcome === "reloading") return;
      setNotice(true);
      // The file is missing in the current build too, which is a fault.
      if (outcome === "no-use") window.reportError(error);
    });
    return () => {
      shown = false;
    };
  }, [error]);

  const reload = async () => {
    if (await sendEdits()) window.location.reload();
    else setAsking(true);
  };

  if (!notice) return null;
  return (
    <div className="flex min-h-[60vh] items-center justify-center p-6">
      <ErrorNotice
        error={null}
        title={t("This page could not be loaded")}
        hint={t(
          "Bowrain may have a new version. Copy any text you have not saved, then try again.",
        )}
        onRetry={() => void reload()}
        className="max-w-lg"
      />
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title={t("Reload and discard unsaved changes?")}
        description={t("Some changes have not reached the server. Reloading discards them.")}
        confirmLabel={t("Reload")}
        variant="destructive"
        onConfirm={() => window.location.reload()}
      />
    </div>
  );
}

/**
 * A route component whose code loads when the route opens.
 *
 * The router's own `lazyRouteComponent` reloads the page once for each error
 * text. Safari's text has no file name, so a tab reloads only once, whatever is
 * missing later. A missing stylesheet causes no reload, and unsaved edits are
 * lost. Here a failed load returns `CodeMissing` as the page instead, so the
 * router has no error to handle.
 */
export function lazyRoute<Name extends string>(
  load: () => Promise<Record<Name, RouteComponent>>,
  name: Name,
): RouteComponent {
  return lazyRouteComponent(
    () =>
      load().catch((error: unknown) => {
        const Missing: RouteComponent = () => <CodeMissing error={error} />;
        return { [name]: Missing } as Record<Name, RouteComponent>;
      }),
    name,
  );
}
