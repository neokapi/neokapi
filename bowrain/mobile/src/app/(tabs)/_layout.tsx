// The tab bar: the system's own (UITabBar on iOS, Material on Android). Each
// tab holds a stack of its own, so a tab keeps its place when another is
// opened. Home browses workspaces, projects and languages; Review lists the
// languages waiting for the person across projects; Explore maps a project
// and opens a page for each thing in it; Activity is a project's feed;
// Pinned holds the team's pinned collections. The account screen opens from
// the avatar in the Home header.
import { NativeTabs } from "expo-router/native-tabs";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

export default function TabsLayout() {
  const { t } = useTranslation();
  const primary = useCSSVariable("--color-primary");
  return (
    <NativeTabs tintColor={String(primary)}>
      <NativeTabs.Trigger name="(home)">
        <NativeTabs.Trigger.Label>{t("tabs.home")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "house", selected: "house.fill" }} md="home" />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="review">
        <NativeTabs.Trigger.Label>{t("tabs.review")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon
          sf={{ default: "rectangle.stack", selected: "rectangle.stack.fill" }}
          md="stacks"
        />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="explore">
        <NativeTabs.Trigger.Label>{t("tabs.explore")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "map", selected: "map.fill" }} md="map" />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="activity">
        <NativeTabs.Trigger.Label>{t("tabs.activity")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "clock", selected: "clock.fill" }} md="history" />
      </NativeTabs.Trigger>
      <NativeTabs.Trigger name="pinned">
        <NativeTabs.Trigger.Label>{t("tabs.pinned")}</NativeTabs.Trigger.Label>
        <NativeTabs.Trigger.Icon sf={{ default: "pin", selected: "pin.fill" }} md="keep" />
      </NativeTabs.Trigger>
    </NativeTabs>
  );
}
