import {
  Button,
  Card,
  CardContent,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useState, type ReactNode } from "react";
import { Check, Copy } from "./icons";

/** The page with the tools an assistant gets, and what it may do. */
export const CONNECT_ASSISTANT_DOCS_URL = "https://bowrain.cloud/docs/connect/mcp";
const INSTALL_DOCS_URL = "https://bowrain.cloud/docs/installation#kapi-for-a-repository";
const HOSTED = "https://app.bowrain.cloud";

interface ConnectAssistantProps {
  /** The address of the server this workspace is on. */
  serverUrl?: string;
  /** Opens the page where the person makes an API token. */
  onCreateToken?: () => void;
  openExternal?: (url: string) => void;
}

/** Text to copy into a terminal or a file. */
function Copyable({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // A browser can reject the clipboard. The text stays on the page to select.
      setCopied(false);
    }
  };
  return (
    <div className="flex items-start gap-2 rounded-md bg-muted/50 p-1 pl-3">
      <pre translate="no" className="min-w-0 flex-1 overflow-x-auto py-1.5 font-mono text-xs">
        {text}
      </pre>
      <Button variant="ghost" size="icon-sm" aria-label={label} onClick={() => void copy()}>
        {copied ? <Check className="text-success" /> : <Copy />}
      </Button>
      <span role="status" className="sr-only">
        {copied ? t("Copied") : ""}
      </span>
    </div>
  );
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <li className="flex gap-3">
      <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-muted text-xs font-semibold text-muted-foreground">
        {n}
      </span>
      <div className="min-w-0 flex-1 space-y-2">
        <h3 className="text-sm leading-6 font-medium">{title}</h3>
        {children}
      </div>
    </li>
  );
}

/**
 * How to connect an assistant, in the two ways there are: with the files of a
 * project on the person's machine, through kapi, or without them, through the
 * server. Each way is a few steps with something to copy.
 */
export function ConnectAssistant({
  serverUrl = HOSTED,
  onCreateToken,
  openExternal,
}: ConnectAssistantProps) {
  const link = (url: string, text: string) => (
    <a
      href={url}
      target="_blank"
      rel="noopener noreferrer"
      className="text-sm text-muted-foreground underline underline-offset-3 hover:text-foreground"
      onClick={(event) => {
        if (!openExternal) return;
        event.preventDefault();
        openExternal(url);
      }}
    >
      {text}
    </a>
  );
  // kapi signs in to Bowrain Cloud unless the command has another server.
  const login = serverUrl === HOSTED ? "kapi auth login" : `kapi auth login --server ${serverUrl}`;
  const config = JSON.stringify(
    {
      mcpServers: {
        bowrain: {
          type: "http",
          url: `${serverUrl}/mcp/`,
          headers: { Authorization: "Bearer <token>" },
        },
      },
    },
    null,
    2,
  );

  return (
    <div className="space-y-4">
      <Tabs defaultValue="files">
        <TabsList>
          <TabsTrigger value="files">{t("In a project folder")}</TabsTrigger>
          <TabsTrigger value="server">{t("Without files")}</TabsTrigger>
        </TabsList>
        <Card>
          <CardContent>
            <TabsContent value="files">
              <ol role="list" className="space-y-6">
                <Step n={1} title={t("Install kapi")}>
                  <Copyable
                    text="brew install neokapi/tap/bowrain-cli"
                    label={t("Copy the command to install")}
                  />
                  {link(INSTALL_DOCS_URL, t("On Windows"))}
                </Step>
                <Step n={2} title={t("Sign in")}>
                  <Copyable text={login} label={t("Copy the command to sign in")} />
                </Step>
                <Step n={3} title={t("Connect, in the folder of the project")}>
                  <Copyable text="kapi connect" label={t("Copy the command to connect")} />
                </Step>
              </ol>
            </TabsContent>
            <TabsContent value="server">
              <ol role="list" className="space-y-6">
                <Step n={1} title={t("Make an API token")}>
                  {onCreateToken && (
                    <Button variant="outline" size="sm" onClick={onCreateToken}>
                      {t("Open API tokens")}
                    </Button>
                  )}
                </Step>
                <Step n={2} title={t("Add the server to your assistant")}>
                  <Copyable text={config} label={t("Copy the settings")} />
                </Step>
              </ol>
            </TabsContent>
          </CardContent>
        </Card>
      </Tabs>
      {link(CONNECT_ASSISTANT_DOCS_URL, t("What a connected assistant can do"))}
    </div>
  );
}
