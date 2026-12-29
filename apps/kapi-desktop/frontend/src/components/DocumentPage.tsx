// A document of the project, opened at a place in it, to read, to edit and to
// decide in any of its languages. Documents, a finding, a suggestion and a
// translation in Review all open it. What is known about the text at the place,
// and about the document, stands beside it.

import { useState } from "react";
import { ArrowLeft } from "lucide-react";
import type { PassageAddress, PassageOnly } from "@neokapi/contract-types";
import { parseEditionKey } from "@neokapi/kapi-format";
import { DocumentChecks, useDocumentText } from "@neokapi/project-screens";
import {
  Button,
  HelpButton,
  ReviewLanguageSelect,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  ToggleGroup,
  ToggleGroupItem,
} from "@neokapi/ui-primitives";
import {
  DocumentView,
  type DocumentPanel,
  type PassageReading,
} from "@neokapi/ui-primitives/passage";
import { t } from "@neokapi/i18n-react/runtime";
import { useHeldText } from "../context/TypedTextContext";
import { useDocumentAccess } from "../lib/document";
import { resolvedTargetLanguages } from "../lib/languages";
import { addressOf } from "../lib/places";
import { desktopView, documentView } from "../lib/screenTargets";
import type { KapiProject } from "../types/api";
import { AboutText } from "./document/AboutText";
import { TranslationFindings } from "./document/TranslationFindings";

export interface DocumentPageProps {
  tabID: string;
  project: KapiProject;
  /** The place the page is at. */
  at: PassageAddress;
  /** The page the way back leads to. */
  back?: string;
  onNavigate: (view: string) => void;
  /** The person chose a language to read in; undefined is the original. */
  onLanguage?: (language: string | undefined) => void;
}

/** The name on the way back, for the page the document was opened from. */
function backLabel(view: string): string {
  const { place, page } = addressOf(view);
  if (place === "home") return t("Back to Home");
  if (place === "review") return t("Back to Review");
  if (place === "context") return t("Back to Explore");
  return page === "checks" ? t("Back to Checks") : t("Back to Documents");
}

export function DocumentPage({
  tabID,
  project,
  at,
  back = "content:documents",
  onNavigate,
  onLanguage,
}: DocumentPageProps) {
  const languages = resolvedTargetLanguages(project);
  const access = useDocumentAccess(tabID, at.doc, languages.length);
  const text = useDocumentText(access.text, `${at.doc}#${at.block ?? ""}@${at.edition ?? ""}`);
  const [reading, setReading] = useState<PassageReading>("edition");
  const [beside, setBeside] = useState<"text" | "document">();
  const [narrowed, setNarrowed] = useState<{ doc: string; only?: PassageOnly }>();
  useHeldText(tabID, text.unsaved);

  // The page stays where it is while the person goes on in it, and the way back
  // leads to where the document was opened from.
  const goTo = (to: PassageAddress) => {
    // The words the person is writing stay on the page until they are saved.
    if (text.unsaved) text.hold();
    else onNavigate(documentView(to, back));
  };
  const show = (only: PassageOnly | undefined, to: PassageAddress) => {
    if (!text.unsaved) setNarrowed({ doc: at.doc, ...(only && { only }) });
    goTo(to);
  };
  const source = project.defaults?.source_language;
  const language = at.edition && parseEditionKey(at.edition).locale;

  const panel: DocumentPanel = {
    label: t("About the text"),
    render: (close, place) => {
      const open = (to: PassageAddress) => {
        close();
        goTo(to);
      };
      const document = (
        <>
          <TranslationFindings
            tabID={tabID}
            doc={at.doc}
            language={language}
            place={at.block}
            onPlace={open}
          />
          <DocumentChecks
            port={access.checks}
            path={at.doc}
            translation={language}
            place={at.block}
            onPlace={(block) =>
              open({ doc: at.doc, block, ...(at.edition && { edition: at.edition }) })
            }
            fixAll={access.fixAll}
            navigate={(target) => onNavigate(desktopView(target))}
          />
        </>
      );
      if (!place) return document;
      return (
        <Tabs
          // The original has its findings and its rules under the document.
          value={beside ?? (at.edition ? "text" : "document")}
          onValueChange={(v) => setBeside(v as typeof beside)}
        >
          <TabsList className="mb-3">
            <TabsTrigger value="text">{t("This block")}</TabsTrigger>
            <TabsTrigger value="document">{t("Document")}</TabsTrigger>
          </TabsList>
          <TabsContent value="text">
            <AboutText
              tabID={tabID}
              at={place}
              changes={access.changes}
              onUse={
                access.text.rights(place).edit === "write"
                  ? (runs) => {
                      close();
                      void text.save(place, runs);
                    }
                  : undefined
              }
            />
          </TabsContent>
          <TabsContent value="document">{document}</TabsContent>
        </Tabs>
      );
    },
  };

  return (
    <div data-slot="document-page" className="mx-auto w-full max-w-6xl px-6 pb-6">
      <DocumentView
        at={at}
        read={access.passages}
        textFirst
        onPlace={goTo}
        only={narrowed?.doc === at.doc ? narrowed.only : undefined}
        onOnly={show}
        fixes={access.fixes}
        renderPlace={text.renderPlace}
        reading={reading}
        panel={panel}
        backButton={
          <Button size="sm" variant="ghost" onClick={() => onNavigate(back)}>
            <ArrowLeft size={14} />
            {backLabel(back)}
          </Button>
        }
        actions={
          <>
            {at.edition && (
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                aria-label={t("Show")}
                value={reading}
                onValueChange={(v) => v && setReading(v as PassageReading)}
              >
                <ToggleGroupItem value="edition">
                  {t("Text", "how a text is shown")}
                </ToggleGroupItem>
                <ToggleGroupItem value="both">{t("With original")}</ToggleGroupItem>
              </ToggleGroup>
            )}
            {source && languages.length > 0 && (
              <ReviewLanguageSelect
                size="sm"
                label={t("Language")}
                data-slot="document-language"
                lanes={[
                  { language: source, source: true },
                  ...languages.map((l) => ({ language: l })),
                ]}
                value={language ?? source}
                onChange={(to) => {
                  onLanguage?.(to === source ? undefined : to);
                  goTo({
                    doc: at.doc,
                    ...(at.block && { block: at.block }),
                    ...(to !== source && { edition: to }),
                  });
                }}
              />
            )}
            <HelpButton topic="reader" />
          </>
        }
      />
    </div>
  );
}
