// The person's avatar in the Home header, which opens the account screen:
// the person, the server, the app's appearance, and signing out.
import { router } from "expo-router";
import { Pressable } from "react-native";
import { useTranslation } from "react-i18next";

import { useProfile } from "../../lib/profile";
import { Avatar } from "../feed/Avatar";

export function AccountButton() {
  const { t } = useTranslation();
  const profile = useProfile();
  return (
    <Pressable
      testID="home-account"
      accessibilityRole="button"
      accessibilityLabel={t("account.open", { name: profile.name })}
      hitSlop={6}
      onPress={() => router.push("/account")}
      className="size-11 items-center justify-center active:opacity-70"
    >
      <Avatar actor={{ id: profile.key, kind: "person" }} name={profile.name} size={32} />
    </Pressable>
  );
}
