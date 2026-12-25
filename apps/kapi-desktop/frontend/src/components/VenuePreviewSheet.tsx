// The Bowrain preview: the project's Home and its rules as a Bowrain project page
// draws them, read-only (page-patterns "Reader"). Home names the project, and a
// label beside the title names where the screens read it: the Bowrain server, or
// this Mac. Home and Rules are tabs. A document opens in the sheet, in the view
// every app shows a document in, and Back returns to Home. The Rules tab holds
// the questions waiting for a person and Kept by, the rules in force with who
// kept each.
//
// The sheet draws the screens through the port it is given. A port with the
// reads alone draws no Keep, no Fix and no check action. A read of Home, the
// questions or Kept by that the server refuses replaces the body with the
// server's words and the one action that answers them; a read of a document that
// a sign-in or Bowrain answers does the same, with the way back to Home. A
// connected project that this Mac holds no sign-in for is previewed from this
// Mac, with a second label naming the server and the command that signs in.

import { useCallback, useMemo, useState } from "react";
import { ArrowLeft, ExternalLink, ShieldAlert } from "lucide-react";
import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import {
  DecideScreen,
  DocumentChecks,
  KeptRulesScreen,
  OverviewScreen,
  type OverviewPort,
  type ScreenTarget,
} from "@neokapi/project-screens";
import {
  Badge,
  Button,
  EmptyState,
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@neokapi/ui-primitives";
import { DocumentView, type PassageRead } from "@neokapi/ui-primitives/passage";
import { PreviewRefusalError, previewOpens, type PreviewSource } from "../lib/previewPort";
import type { PreviewRefusal } from "../types/api";

type PreviewTab = "overview" | "rules";

export interface VenuePreviewSheetProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectName: string;
  /** What the screens read through; keep it stable across renders. */
  port: OverviewPort;
  /** Where the port reads the project. */
  source?: PreviewSource;
  /** The Bowrain server the recipe connects to, which Sign in names. */
  serverURL?: string;
  /** The project on Bowrain, which Open Bowrain opens. */
  projectURL?: string | null;
  /** The recipe connects to serverURL and this Mac holds no sign-in for it. */
  signedOut?: boolean;
  /** The tab the sheet opens on. */
  defaultTab?: PreviewTab;
}

export function VenuePreviewSheet({
  open,
  onOpenChange,
  projectName,
  port,
  source = "local",
  serverURL,
  projectURL,
  signedOut,
  defaultTab = "overview",
}: VenuePreviewSheetProps) {
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        data-slot="venue-preview"
        className="gap-0 p-0 data-[side=right]:w-full data-[side=right]:sm:max-w-3xl data-[side=right]:lg:max-w-5xl"
      >
        <SheetHeader className="flex-row flex-wrap items-center gap-2 border-b border-border">
          <SheetTitle data-slot="venue-preview-title">
            {t("Preview", "the Bowrain preview's title")}
          </SheetTitle>
          <Badge variant="outline" data-slot="venue-preview-source" data-source={source}>
            {source === "venue"
              ? t("As Bowrain shows it", "the Bowrain preview's source label")
              : t("As this Mac shows it", "the Bowrain preview's source label")}
          </Badge>
          {signedOut && serverURL && (
            <>
              <Badge variant="outline" data-slot="venue-preview-signed-out">
                {t("Not signed in to {server}", "a preview refusal", {
                  server: serverHost(serverURL),
                })}
              </Badge>
              <SignInCommand serverURL={serverURL} />
            </>
          )}
        </SheetHeader>
        {open && (
          <PreviewBody
            projectName={projectName}
            port={port}
            defaultTab={defaultTab}
            serverURL={serverURL}
            projectURL={projectURL}
          />
        )}
      </SheetContent>
    </Sheet>
  );
}

/** A read that tells `on` of a refusal, before it rejects as it would have. */
function watch<T>(read: Promise<T>, on: (r: PreviewRefusal) => void): Promise<T> {
  return read.catch((e: unknown) => {
    if (e instanceof PreviewRefusalError) on(e.refusal);
    throw e;
  });
}

/** The port of the two tabs, with every read watched for a refusal. */
function tabsPort(port: OverviewPort, on: (r: PreviewRefusal) => void): OverviewPort {
  return {
    overviewSummary: () => watch(port.overviewSummary(), on),
    readerFile: port.readerFile.bind(port),
    decideView: () => watch(port.decideView(), on),
    keptRules: port.keptRules ? () => watch(port.keptRules!(), on) : undefined,
    // A place that cannot be read says so itself, in its question.
    passage: port.passage.bind(port),
    actorName: port.actorName?.bind(port),
  };
}

/**
 * The port of a document, with its text and its findings watched for a refusal
 * the person can answer. The document says any other where it stands, and
 * offers to try again.
 */
function documentPort(port: OverviewPort, on: (r: PreviewRefusal) => void): OverviewPort {
  const answerable = (r: PreviewRefusal) => {
    if (r.action) on(r);
  };
  return {
    ...tabsPort(port, on),
    readerFile: (path) => watch(port.readerFile(path), answerable),
    passage: (request) => watch(port.passage(request), answerable),
  };
}

/** The tabs and what each draws; mounted while the sheet is open, so it opens on Home. */
function PreviewBody({
  projectName,
  port,
  defaultTab,
  serverURL,
  projectURL,
}: {
  projectName: string;
  port: OverviewPort;
  defaultTab: PreviewTab;
  serverURL?: string;
  projectURL?: string | null;
}) {
  const [tab, setTab] = useState<PreviewTab>(defaultTab);
  const [reading, setReading] = useState<PassageAddress | null>(null);
  const [row, setRow] = useState<string | undefined>(undefined);
  const [refusal, setRefusal] = useState<PreviewRefusal | null>(null);
  const [unread, setUnread] = useState<PreviewRefusal | null>(null);
  const [tabs, reader] = useMemo(
    () => [tabsPort(port, setRefusal), documentPort(port, setUnread)],
    [port],
  );
  const read = useCallback<PassageRead>((request) => reader.passage(request), [reader]);

  if (refusal) {
    return <RefusalBody refusal={refusal} serverURL={serverURL} projectURL={projectURL} />;
  }

  const navigate = (target: ScreenTarget) => {
    switch (target.kind) {
      case "overview":
        setReading(null);
        setTab("overview");
        return;
      case "reader":
        setUnread(null);
        setReading({ doc: target.path, ...(target.block && { block: target.block }) });
        setTab("overview");
        return;
      case "rules":
        setRow(target.row);
        setTab("rules");
        return;
      case "kept":
        setTab("rules");
        return;
    }
  };
  const nav = { navigate, canNavigate: previewOpens };
  const home = () => navigate({ kind: "overview" });

  return (
    <Tabs
      value={tab}
      onValueChange={(v) => setTab(v as PreviewTab)}
      className="flex min-h-0 flex-1 flex-col gap-0"
    >
      <TabsList variant="line" className="shrink-0 px-4">
        <TabsTrigger value="overview" data-slot="venue-preview-tab-overview">
          Home
        </TabsTrigger>
        <TabsTrigger value="rules" data-slot="venue-preview-tab-rules">
          Rules
        </TabsTrigger>
      </TabsList>
      <TabsContent value="overview" className="min-h-0 flex-1 overflow-y-auto">
        {reading && unread ? (
          <RefusalBody
            refusal={unread}
            serverURL={serverURL}
            projectURL={projectURL}
            onBack={home}
          />
        ) : reading ? (
          <div className="px-6 pb-6">
            <DocumentView
              at={reading}
              read={read}
              textFirst
              onPlace={setReading}
              backButton={<BackButton onClick={home} />}
              panel={{
                label: t("Findings and rules"),
                render: (close) => (
                  <DocumentChecks
                    {...nav}
                    port={reader}
                    path={reading.doc}
                    place={reading.block}
                    onPlace={(block) => {
                      close();
                      setReading({ doc: reading.doc, block });
                    }}
                  />
                ),
              }}
            />
          </div>
        ) : (
          <OverviewScreen {...nav} port={tabs} projectName={projectName} />
        )}
      </TabsContent>
      <TabsContent value="rules" className="min-h-0 flex-1 overflow-y-auto">
        <div className="h-[28rem] border-b border-border">
          <DecideScreen {...nav} key={row} port={tabs} defaultSelected={row} keyboard={false} />
        </div>
        <div className="p-6">
          <KeptRulesScreen port={tabs} />
        </div>
      </TabsContent>
    </Tabs>
  );
}

/** The way back to Home. */
function BackButton({ onClick }: { onClick: () => void }) {
  return (
    <Button size="sm" variant="ghost" onClick={onClick}>
      <ArrowLeft size={14} aria-hidden />
      {t("Back")}
    </Button>
  );
}

/**
 * The command that signs this Mac in to a server. The address comes from
 * kapi.yaml, so it is quoted when a shell would read more in it than an address.
 */
export function signInCommand(serverURL?: string): string {
  if (!serverURL) return "kapi auth login";
  const plain = /^[\w./:@-]+$/.test(serverURL);
  return `kapi auth login --server ${plain ? serverURL : `'${serverURL.replace(/'/g, `'\\''`)}'`}`;
}

/** A server URL without its scheme. */
function serverHost(serverURL: string): string {
  return serverURL.replace(/^[a-z]+:\/\//, "");
}

/** Sign in, as the command that signs this Mac in to the server. */
function SignInCommand({ serverURL }: { serverURL?: string }) {
  return (
    <span className="flex flex-wrap items-center justify-center gap-2">
      <span className="text-xs font-medium">{t("Sign in")}</span>
      <Badge
        variant="outline"
        data-slot="venue-preview-sign-in"
        translate="no"
        className="font-mono text-[11px] font-normal text-muted-foreground"
      >
        {signInCommand(serverURL)}
      </Badge>
    </span>
  );
}

/**
 * What the server said, word for word, with the one action that answers it:
 * Sign in for a sign-in the server does not take or this Mac does not hold,
 * Open Bowrain for a permission or a project the person settles there. In
 * place of a document, Back returns to Home.
 */
function RefusalBody({
  refusal,
  serverURL,
  projectURL,
  onBack,
}: {
  refusal: PreviewRefusal;
  serverURL?: string;
  projectURL?: string | null;
  onBack?: () => void;
}) {
  const host = serverURL ? serverHost(serverURL) : "";
  const title =
    refusal.message ||
    (host
      ? t("Not signed in to {server}", "a preview refusal", { server: host })
      : t("Not signed in to Bowrain", "a preview refusal"));
  let action: React.ReactNode = null;
  if (refusal.action === "sign_in") {
    action = <SignInCommand serverURL={serverURL} />;
  } else if (refusal.action === "open" && projectURL) {
    action = (
      <Button size="sm" variant="outline" asChild>
        <a
          href={projectURL}
          target="_blank"
          rel="noopener noreferrer"
          data-slot="venue-preview-open"
        >
          Open Bowrain
          <ExternalLink size={13} aria-hidden />
        </a>
      </Button>
    );
  }
  return (
    <div data-slot="venue-preview-refusal" role="alert" className="p-6">
      {onBack && (
        <div className="mb-3">
          <BackButton onClick={onBack} />
        </div>
      )}
      <EmptyState
        icon={<ShieldAlert size={20} className="mx-auto" aria-hidden />}
        title={title}
        description={refusal.status ? t("HTTP {status}", { status: refusal.status }) : undefined}
        action={action}
      />
    </div>
  );
}
