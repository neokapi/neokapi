// One page of a language's deck: a component's strings, or a document walked
// section by section. It opens at the page's first waiting translation, and
// Next section moves to the container of the next one waiting in the document.
// The page screen draws it over the window, and a wide review deck draws it
// beside the list of pages.
import type { ProjectScope, ReviewContainer } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";
import { Pressable, Text, View } from "react-native";

import { reviewContainerKey } from "../lib/deckRead";
import { pageCard, type OpenedPage } from "../lib/pages";
import { InContextView, type InContextViewProps, type LoadContainer } from "./InContextView";

export interface PageSectionsProps extends Pick<
  InContextViewProps,
  "decided" | "readOnly" | "onApprove" | "onFix" | "loadIndex" | "loadConcept"
> {
  page: OpenedPage;
  scope: ProjectScope;
  locale: string;
  load: LoadContainer;
  /** Goes back to the list of pages. Left out when the list is beside the page. */
  onBack?: () => void;
}

export function PageSections({ page, scope, locale, load, onBack, ...view }: PageSectionsProps) {
  const [current, setCurrent] = useState(page.firstBlockId);
  const card = useMemo(
    () => pageCard(current, locale, page.collectionId),
    [current, locale, page.collectionId],
  );
  // The same query InContextView reads, for where the document goes next.
  const container = useQuery<ReviewContainer>({
    queryKey: reviewContainerKey(scope, current, locale),
    queryFn: useCallback(({ signal }: { signal: AbortSignal }) => load(card, signal), [load, card]),
    staleTime: 60_000,
  });

  const isDocument = page.kind === "document";
  const next = isDocument ? container.data?.nextWaiting : undefined;
  const footer = container.data ? (
    <View className="gap-3 pt-6">
      {next ? (
        <Pressable
          testID="page-next"
          accessibilityRole="button"
          onPress={() => setCurrent(next)}
          className="bg-primary items-center rounded-full px-6 py-3 active:opacity-80"
        >
          <Text className="text-primary-foreground text-base font-semibold">Next section</Text>
        </Pressable>
      ) : isDocument ? (
        <Text className="text-muted-foreground text-center text-sm">
          Nothing else waits in this document.
        </Text>
      ) : null}
      {onBack ? (
        <Pressable
          testID="page-done"
          accessibilityRole="button"
          onPress={onBack}
          hitSlop={12}
          className="items-center py-2"
        >
          <Text className="text-primary text-sm font-semibold">Back to pages</Text>
        </Pressable>
      ) : null}
    </View>
  ) : null;

  return (
    <InContextView key={current} card={card} scope={scope} load={load} footer={footer} {...view} />
  );
}
