import { useCallback } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useApi, type NotificationInfo } from "@neokapi/ui";
import { usePlatform } from "../platform";
import { notificationsQueryOptions } from "../queries";

/** An address on another site, such as a pull request. */
const ANOTHER_SITE = /^https?:\/\//;

/**
 * The signed-in person's notifications, as the props the top bar shows them
 * with. A click opens the address the server stored on the notification: a page
 * of this app through the router, another site outside it. A notification with
 * no address is only marked read.
 */
export function useNotifications(workspaceSlug: string) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const platform = usePlatform();
  const { data } = useQuery(notificationsQueryOptions(api, workspaceSlug));

  const refreshAfter = useCallback(
    (change: Promise<void>) => {
      void change.finally(() =>
        queryClient.invalidateQueries({ queryKey: ["notifications", workspaceSlug] }),
      );
    },
    [queryClient, workspaceSlug],
  );

  const onNotificationClick = useCallback(
    ({ link_url: link }: NotificationInfo) => {
      if (!link) return;
      if (ANOTHER_SITE.test(link)) platform.openExternal(link);
      else void navigate({ href: link });
    },
    [navigate, platform],
  );

  return {
    notifications: data?.notifications,
    unreadCount: data?.unread_count,
    onMarkNotificationRead: (id: string) =>
      refreshAfter(api.markNotificationRead(workspaceSlug, id)),
    onMarkAllNotificationsRead: () => refreshAfter(api.markAllNotificationsRead(workspaceSlug)),
    onDeleteNotification: (id: string) => refreshAfter(api.deleteNotification(workspaceSlug, id)),
    onNotificationClick,
  };
}
