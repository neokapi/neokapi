// The right side of Content before the person chooses a document from the list:
// the one they opened the last time in this project, or else the first in the
// list. It stays the same until the app starts again, so Back from a document
// opened later leads to it.
import { Stack } from "expo-router";
import { useEffect } from "react";
import { View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { documentsOf, useDocuments } from "../../lib/documents";
import { forgetPlace, lastOpened, setOpensOn, useOpensOn } from "../../lib/lastOpened";
import { useOpened } from "../../lib/parts";
import { useReadState } from "../../lib/readState";
import type { RecentProject } from "../../lib/recentProject";
import { DocumentPage } from "../explore/DocumentScreen";
import { QueryState } from "../List";
import { NothingOpen } from "../SplitLayout";

const forgetDocument = () => forgetPlace("content");

export function OpeningDocument({ recent }: { recent: RecentProject }) {
  const { ws, project } = recent;
  const place = useOpensOn("content", recent);
  // The list beside this makes the same request, once the tab is on view.
  const opened = useOpened();
  const files = useDocuments({ workspace: ws, project }, undefined, opened);
  const read = useReadState(files);
  const first = documentsOf(files.data?.pages)[0];
  useEffect(() => {
    if (place) return;
    const last = lastOpened("content", { ws, project });
    if (last) setOpensOn("content", last);
    else if (first) {
      setOpensOn("content", { ws, project, item: first.item, locales: first.locales });
    }
  }, [place, ws, project, first]);

  if (place && opened) {
    return (
      <View testID="explore-document-page" collapsable={false} className="flex-1">
        <DocumentPage
          ws={ws}
          project={project}
          item={place.item}
          locales={place.locales}
          onAbsent={forgetDocument}
        />
      </View>
    );
  }
  return read === "loading" ? (
    <QueryState query={files} shape="document" size="screen" />
  ) : (
    // The list beside this shows that there is no document, or what failed.
    <>
      <NoTitle />
      <View testID="no-document" className="bg-background flex-1" />
    </>
  );
}

/** Takes back what a document set in the header. */
function NoTitle() {
  return <Stack.Screen options={{ title: "", headerRight: undefined }} />;
}

/** The right side before a project is open. */
export function NoDocument() {
  return (
    <>
      <NoTitle />
      <NothingOpen icon="document-text-outline" title={t("Choose a document to read it here")} />
    </>
  );
}
