import { useState, useEffect, useRef } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives/components/ui/button";
import { Input } from "@neokapi/ui-primitives/components/ui/input";
import {
  Collapsible,
  CollapsibleTrigger,
  CollapsibleContent,
} from "@neokapi/ui-primitives/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neokapi/ui-primitives/components/ui/dialog";
import { Check, Loader2, ChevronRight, ChevronDown } from "lucide-react";
import type { ConnectionInfo } from "../hooks/useApi";

import { Backend } from "../api/backend";
import {
  cloudServerUrl,
  currentServer,
  deepLinkVerdict,
  defaultServer,
  localServerUrl,
  normalizeServerUrl,
  optionServer,
  serverHost,
  serverOption,
  type ServerOption,
} from "@neokapi/bowrain-client";
import { dropDeepLink, useDeepLink, type DeepLink } from "../lib/deepLink";
import { devBuild, loadServerChoice, saveServerChoice } from "../lib/serverChoice";

interface ServerConnectProps {
  onConnect: (serverURL: string) => Promise<ConnectionInfo>;
  onStartLogin: (serverURL: string) => Promise<void>;
  onWaitForLogin: () => Promise<boolean>;
  onCancelLogin: () => Promise<void>;
  /** Offer the local stack. Development builds only; tests set it. */
  dev?: boolean;
}

type Stage = "url" | "waiting";

function OptionRow({
  option,
  title,
  detail,
  selected,
  onSelect,
}: {
  option: ServerOption;
  title: string;
  detail?: string;
  selected: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      data-testid={`server-option-${option}`}
      onClick={onSelect}
      className="flex w-full items-center gap-3 border-b border-border px-3 py-2.5 text-left last:border-b-0 hover:bg-muted/50"
    >
      <span className="flex-1">
        <span className="block text-sm">{title}</span>
        {detail ? <span className="block text-xs text-muted-foreground">{detail}</span> : null}
      </span>
      <span className="flex size-4 items-center justify-center">
        {selected ? <Check className="size-4 text-primary" /> : null}
      </span>
    </button>
  );
}

export function ServerConnect({
  onConnect,
  onStartLogin,
  onWaitForLogin,
  onCancelLogin,
  dev = devBuild,
}: ServerConnectProps) {
  const [stage, setStage] = useState<Stage>("url");
  const [defaultURL, setDefaultURL] = useState(cloudServerUrl);
  const [defaultKnown, setDefaultKnown] = useState(false);
  // The server the next sign-in uses: the last one chosen, else the default.
  const [server, setServer] = useState(() => currentServer(loadServerChoice(), cloudServerUrl));
  const [selected, setSelected] = useState<ServerOption>(() => serverOption(server, dev));
  const [typed, setTyped] = useState(() => (selected === "custom" ? server : ""));
  const [invalid, setInvalid] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [optionsOpen, setOptionsOpen] = useState(() => loadServerChoice() !== null);

  // The default is the backend's: the server an organisation preset (a
  // managed preference, KAPI_SERVER_URL or the config file), else Bowrain
  // Cloud. A person who never chose a server follows it.
  useEffect(() => {
    const apply = (url: string) => {
      setDefaultURL(url);
      setDefaultKnown(true);
      if (loadServerChoice() === null) {
        setServer(url);
        setSelected(serverOption(url, dev));
        if (serverOption(url, dev) === "custom") setTyped(url);
      }
    };
    Backend.GetDefaultServerURL()
      .then((url: string) => apply(defaultServer(url)))
      .catch(() => apply(cloudServerUrl));
  }, [dev]);

  // A server a deep link names that the app does not know yet, waiting for the
  // person to accept it. Nothing is saved until they do.
  const [pendingServer, setPendingServer] = useState<string | null>(null);

  // Opening a Bowrain web link picks the server it belongs to. A link comes
  // from outside the app, so only a server the app already knows switches at
  // once; any other asks first, and an unsafe one is dropped. Each link is
  // judged once, so a server the person picks afterwards stays, and the link
  // waits for its page until they are signed in.
  const link = useDeepLink();
  const judged = useRef<DeepLink | null>(null);
  useEffect(() => {
    if (!link || !defaultKnown || judged.current === link) return;
    judged.current = link;
    const { verdict, url } = deepLinkVerdict(link.server_url, {
      defaultUrl: defaultURL,
      chosen: server,
      dev,
    });
    if (!url || verdict === "refuse") {
      dropDeepLink();
      return;
    }
    if (verdict === "confirm") {
      setPendingServer(url);
      return;
    }
    choose(url);
    setOptionsOpen(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [link, defaultKnown, defaultURL, server, dev]);

  const acceptPendingServer = () => {
    if (pendingServer) {
      choose(pendingServer);
      setOptionsOpen(true);
    }
    setPendingServer(null);
  };

  const declinePendingServer = () => {
    dropDeepLink();
    setPendingServer(null);
  };

  const choose = (url: string) => {
    const option = serverOption(url, dev);
    setServer(url);
    setSelected(option);
    setTyped(option === "custom" ? url : "");
    setInvalid(false);
    saveServerChoice(url, defaultURL);
  };

  const chooseOption = (option: Exclude<ServerOption, "custom">) => choose(optionServer(option));

  // The server a sign-in now would use, or null when the typed address is not one.
  const target = (): string | null => {
    if (selected !== "custom") return server;
    return normalizeServerUrl(typed);
  };

  // Try connecting with stored auth first, then start PKCE login.
  const handleConnect = async () => {
    const url = target();
    if (!url) {
      setInvalid(true);
      setOptionsOpen(true);
      return;
    }
    choose(url);
    setLoading(true);
    setError(null);
    try {
      const result = await onConnect(url);
      if (result.state === "connected") {
        // App.tsx moves on to the workspace.
        return;
      }
    } catch {
      // No stored sign-in, or it expired: sign in through the browser.
    }
    try {
      await onStartLogin(url);
      setStage("waiting");
      setLoading(false);
      try {
        const authorized = await onWaitForLogin();
        if (authorized) {
          await onConnect(url);
        }
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
        setStage("url");
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setLoading(false);
    }
  };

  const handleCancel = async () => {
    await onCancelLogin();
    setStage("url");
    setError(null);
  };

  const isDefault = selected !== "custom" && server === defaultURL;

  return (
    // min-h-full, not h-full: fills and centres when there is room, grows past
    // it when there is not, so the enclosing scroll region can reach the rest.
    <div className="flex min-h-full flex-col items-center justify-center gap-8 p-4">
      <div className="text-center">
        <h2 className="text-2xl font-semibold mb-2">{t("Welcome to Bowrain")}</h2>
        <p className="text-muted-foreground text-sm max-w-md">
          {t("Sign in to collaborate with your team on translation projects.")}
        </p>
        {isDefault ? null : (
          <p data-testid="server-host" className="mt-2 text-sm text-muted-foreground">
            {serverHost(selected === "custom" ? (normalizeServerUrl(typed) ?? typed) : server)}
          </p>
        )}
      </div>

      <div className="w-full max-w-md space-y-4">
        {stage === "url" && (
          <>
            {error && <p className="text-sm text-destructive">{error}</p>}

            <Button className="w-full" onClick={handleConnect} disabled={loading}>
              {loading && <Loader2 className="w-4 h-4 mr-2 animate-spin" />}
              {t("Sign in")}
            </Button>

            <Collapsible open={optionsOpen} onOpenChange={setOptionsOpen}>
              <CollapsibleTrigger
                data-testid="server-settings"
                className="flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
              >
                {optionsOpen ? (
                  <ChevronDown className="w-3 h-3" />
                ) : (
                  <ChevronRight className="w-3 h-3" />
                )}
                {t("Server")}
              </CollapsibleTrigger>
              <CollapsibleContent className="space-y-3 pt-3">
                <div
                  role="radiogroup"
                  aria-label={t("Server")}
                  className="overflow-hidden rounded-md border border-border"
                >
                  <OptionRow
                    option="cloud"
                    title={t("Use Bowrain Cloud")}
                    detail={serverHost(cloudServerUrl)}
                    selected={selected === "cloud"}
                    onSelect={() => chooseOption("cloud")}
                  />
                  {dev ? (
                    <OptionRow
                      option="local"
                      title={t("Local stack")}
                      detail={serverHost(localServerUrl)}
                      selected={selected === "local"}
                      onSelect={() => chooseOption("local")}
                    />
                  ) : null}
                  <OptionRow
                    option="custom"
                    title={t("Specify a different server")}
                    selected={selected === "custom"}
                    onSelect={() => {
                      setSelected("custom");
                      setInvalid(false);
                    }}
                  />
                </div>
                {selected === "custom" && (
                  <div className="space-y-2">
                    <Input
                      data-testid="server-url"
                      aria-label={t("Specify a different server")}
                      placeholder="https://bowrain.example.com"
                      value={typed}
                      autoFocus={typed === ""}
                      onChange={(e: React.ChangeEvent<HTMLInputElement>) => {
                        setTyped(e.target.value);
                        setInvalid(false);
                      }}
                      onKeyDown={(e: React.KeyboardEvent<HTMLInputElement>) =>
                        e.key === "Enter" && handleConnect()
                      }
                      disabled={loading}
                    />
                    {invalid && (
                      <p data-testid="server-invalid" className="text-sm text-destructive">
                        {t("Enter a web address, such as https://bowrain.example.com.")}
                      </p>
                    )}
                  </div>
                )}
              </CollapsibleContent>
            </Collapsible>
          </>
        )}

        {stage === "waiting" && (
          <div className="space-y-4 text-center">
            <Loader2 className="w-8 h-8 animate-spin text-primary mx-auto" />
            <p className="text-sm text-muted-foreground">
              {t("Completing sign-in in your browser...")}
            </p>
            {error && <p className="text-sm text-destructive">{error}</p>}
            <Button variant="outline" onClick={handleCancel}>
              {t("Cancel")}
            </Button>
          </div>
        )}
      </div>

      <Dialog
        open={pendingServer !== null}
        onOpenChange={(open) => {
          if (!open) declinePendingServer();
        }}
      >
        <DialogContent showCloseButton={false} data-testid="server-confirm">
          <DialogHeader>
            <DialogTitle>
              {t("Sign in at {host}?", { host: serverHost(pendingServer ?? "") })}
            </DialogTitle>
            <DialogDescription>
              {t(
                "The link you opened belongs to a server this app has not used. Sign in there only if you trust it.",
              )}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              data-testid="server-confirm-cancel"
              autoFocus
              onClick={declinePendingServer}
            >
              {t("Cancel")}
            </Button>
            <Button
              data-testid="server-confirm-accept"
              onClick={acceptPendingServer}
              className="sm:ml-4"
            >
              {t("Use this server")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
