// One language's review deck split by collection, as a page of the Review tab.
import { useLocalSearchParams, useRouter } from "expo-router";
import { useCallback } from "react";

import { LanguageCollections } from "../../../../../components/review/LanguageCollections";

export default function LanguagePage() {
  const { ws, project, locale } = useLocalSearchParams<{
    ws: string;
    project: string;
    locale: string;
  }>();
  const router = useRouter();
  // A server without the split has one deck for the language, which opens instead.
  const openDeck = useCallback(
    () => router.replace({ pathname: "/[ws]/[project]/[locale]", params: { ws, project, locale } }),
    [router, ws, project, locale],
  );
  return <LanguageCollections ws={ws} project={project} locale={locale} onNoSplit={openDeck} />;
}
