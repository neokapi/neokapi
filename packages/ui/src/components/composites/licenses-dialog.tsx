import { useEffect, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../ui/dialog";
import { LinesShape } from "../LoadingShapes";

/**
 * The files a desktop build puts in its bundle: the license of the app with
 * those of its Go libraries (scripts/binary-licenses.sh), and those of the
 * packages in the bundle itself (`build.license` in the app's vite.config.ts).
 */
const FILES = ["/licenses/libraries.txt", "/licenses/packages.md"];

/** One file, or nothing when the build has none. A dev server answers with its page. */
async function readFile(path: string, signal: AbortSignal): Promise<string> {
  const res = await fetch(path, { signal });
  if (!res.ok || res.headers.get("content-type")?.includes("text/html")) return "";
  return res.text();
}

export interface LicensesDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** The license of a desktop app, and of the open source software in it. */
export function LicensesDialog({ open, onOpenChange }: LicensesDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>Licenses</DialogTitle>
          <DialogDescription>
            {t("The license of this app, and of the open source software in it.")}
          </DialogDescription>
        </DialogHeader>
        <LicenseTexts />
      </DialogContent>
    </Dialog>
  );
}

function LicenseTexts() {
  const [texts, setTexts] = useState<string[]>();
  useEffect(() => {
    const reading = new AbortController();
    Promise.all(FILES.map((path) => readFile(path, reading.signal)))
      .then((read) => setTexts(read.filter(Boolean)))
      .catch(() => {
        if (!reading.signal.aborted) setTexts([]);
      });
    return () => reading.abort();
  }, []);

  if (!texts) return <LinesShape lines={6} />;
  if (texts.length === 0) {
    return <p className="text-sm">This build of the app does not contain the license texts.</p>;
  }
  return (
    <pre
      translate="no"
      tabIndex={0}
      aria-label="License texts"
      className="min-h-0 flex-1 overflow-auto rounded-md border bg-muted/40 p-4 font-mono text-xs whitespace-pre-wrap"
    >
      {texts.join("\n\n")}
    </pre>
  );
}
