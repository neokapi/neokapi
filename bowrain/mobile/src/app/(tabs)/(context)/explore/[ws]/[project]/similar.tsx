// "More like this" for one block, on a page of its own: opened from an item
// in a feed entry's touched list. The three ways a block can be like another
// are chips, as on the block's page.
import { useLocalSearchParams } from "expo-router";
import { ScrollView, Text } from "react-native";

import { MoreLikeThis } from "../../../../../../components/explore/BlockPage";
import { openNode } from "../../../../../../lib/explore";
import { routeValue } from "../../../../../../lib/routeParams";
import { readable } from "../../../../../../lib/wide";

export default function SimilarScreen() {
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    block: string;
    label?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const block = routeValue(params.block) ?? "";
  const label = routeValue(params.label);
  return (
    <ScrollView
      testID="explore-similar"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName={`gap-2 pt-2 pb-10 ${readable}`}
    >
      {label ? (
        <Text className="text-foreground px-5 text-lg" numberOfLines={3}>
          {label}
        </Text>
      ) : null}
      <MoreLikeThis
        scope={{ workspace: ws, project }}
        block={block}
        onOpen={(ref) => openNode(ws, project, ref)}
      />
    </ScrollView>
  );
}
