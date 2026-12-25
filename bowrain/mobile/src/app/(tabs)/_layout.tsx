// The tab bar: the system's own (UITabBar on iOS, Material on Android), with
// the names every Bowrain app and Kapi Desktop use. Each tab holds a stack of
// its own, so a tab keeps its place when another is opened.
//
// Home browses workspaces and projects, and shows a project's activity.
// Review lists the suggestions and the translations waiting for the person
// across projects. Content holds a project's documents and languages, and
// Context what governs them: the explorer's map and the pinned collections.
// Settings holds the person's account, the server and the app's appearance.
import { NativeTabs } from "expo-router/native-tabs";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { badgeOf, useWaitingCount } from "../../lib/home";

export default function TabsLayout() {
  const primary = useCSSVariable("--color-primary");
  const waiting = useWaitingCount();
  const badge = badgeOf(waiting);
  return (
    <NativeTabs tintColor={String(primary)}>
      <NativeTabs.Trigger name="(home)" testID="tab-home">
        <NativeTabs.Trigger.Label>{t("Home")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "house", selected: "house.fill" }} md="home" />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger
        name="review"
        testID="tab-review"
        accessibilityLabel={
          badge === undefined
            ? undefined
            : t(
                "{count, plural, one {Review, 1 waiting} other {Review, {count, number} waiting}}",
                {
                  count: waiting,
                },
              )
        }
      >
        <NativeTabs.Trigger.Label>{t("Review")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon
          sf={{ default: "rectangle.stack", selected: "rectangle.stack.fill" }}
          md="stacks"
        />
        <NativeTabs.Trigger.Badge hidden={badge === undefined}>{badge}</NativeTabs.Trigger.Badge>
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="content" testID="tab-content">
        <NativeTabs.Trigger.Label>{t("Content")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon
          sf={{ default: "doc.text", selected: "doc.text.fill" }}
          md="description"
        />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="(context)" testID="tab-context">
        <NativeTabs.Trigger.Label>{t("Context")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "map", selected: "map.fill" }} md="map" />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="settings" testID="tab-settings">
        <NativeTabs.Trigger.Label>{t("Settings")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon
          sf={{ default: "gearshape", selected: "gearshape.fill" }}
          md="settings"
        />
      </NativeTabs.Trigger>
    </NativeTabs>
  );
}
