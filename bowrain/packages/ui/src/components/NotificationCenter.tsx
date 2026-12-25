import { t } from "@neokapi/i18n-react/runtime";
import { When } from "@neokapi/ui-primitives";
import { useState, useEffect, useRef, useCallback } from "react";
import type { NotificationInfo } from "../types/api";
import { Bell, Check, Trash2 } from "./icons";

interface NotificationCenterProps {
  notifications: NotificationInfo[];
  unreadCount: number;
  onMarkRead: (id: string) => void;
  onMarkAllRead: () => void;
  onDelete: (id: string) => void;
  onNotificationClick?: (notification: NotificationInfo) => void;
}

/** Notification icon type → color mapping. */
function typeColor(type: string): string {
  switch (type) {
    case "review.assigned":
      return "text-info";
    // A review ends with a yes or a no, and the title says which.
    case "review.completed":
      return "text-foreground";
    case "extraction.completed":
      return "text-purple-500";
    case "task.assigned":
    case "content.ready":
      return "text-info";
    case "content.available":
      return "text-teal-500";
    case "quality.gate.failed":
      return "text-destructive";
    case "flow.failed":
      return "text-destructive";
    default:
      return "text-muted-foreground";
  }
}

export function NotificationCenter({
  notifications,
  unreadCount,
  onMarkRead,
  onMarkAllRead,
  onDelete,
  onNotificationClick,
}: NotificationCenterProps) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);

  // Close on outside click.
  useEffect(() => {
    if (!open) return;
    function handleClick(e: MouseEvent) {
      if (ref.current && !ref.current.contains(e.target as Node)) {
        setOpen(false);
      }
    }
    document.addEventListener("mousedown", handleClick);
    return () => document.removeEventListener("mousedown", handleClick);
  }, [open]);

  const toggle = useCallback(() => setOpen((prev) => !prev), []);

  return (
    <div ref={ref} className="relative">
      {/* A dot, not a number: the one number of the frame is Review's. */}
      <button
        className="flex items-center justify-center w-7 h-7 rounded bg-transparent border-none cursor-pointer transition-colors text-muted-foreground hover:text-foreground relative"
        title="Notifications"
        aria-label={
          unreadCount > 0
            ? t("Notifications, {count, number} unread", { count: unreadCount })
            : undefined
        }
        onClick={toggle}
      >
        <Bell className="w-4 h-4" />
        {unreadCount > 0 && (
          <span
            data-slot="unread-dot"
            className="absolute top-0.5 right-0.5 size-2 rounded-full bg-destructive ring-2 ring-background"
          />
        )}
      </button>

      {/* Dropdown panel */}
      {open && (
        <div className="absolute right-0 top-full mt-2 w-80 max-sm:fixed max-sm:inset-x-2 max-sm:top-11 max-sm:mt-0 max-sm:w-auto max-h-96 rounded-lg border border-border bg-popover text-popover-foreground shadow-xl overflow-hidden z-50">
          {/* Header */}
          <div className="flex items-center justify-between px-3 py-2 border-b border-border">
            <span className="text-sm font-medium">Notifications</span>
            {unreadCount > 0 && (
              <button
                className="text-xs text-muted-foreground hover:text-foreground"
                onClick={onMarkAllRead}
              >
                Mark all read
              </button>
            )}
          </div>

          {/* List */}
          <div className="overflow-y-auto max-h-80">
            {notifications.length === 0 ? (
              <div className="px-3 py-8 text-center text-sm text-muted-foreground">
                No notifications
              </div>
            ) : (
              notifications.map((n) => (
                <div
                  key={n.id}
                  className={`flex items-start gap-2 px-3 py-2.5 border-b border-border/50 last:border-b-0 hover:bg-accent/50 transition-colors cursor-pointer ${!n.read ? "bg-accent/20" : ""}`}
                  onClick={() => {
                    if (!n.read) onMarkRead(n.id);
                    setOpen(false);
                    onNotificationClick?.(n);
                  }}
                >
                  {/* Unread dot */}
                  <div className="pt-1.5 w-2 shrink-0">
                    {!n.read && <div className="w-1.5 h-1.5 rounded-full bg-primary" />}
                  </div>

                  {/* Content */}
                  <div className="flex-1 min-w-0">
                    <div className={`text-xs font-medium line-clamp-2 ${typeColor(n.type)}`}>
                      {n.title}
                    </div>
                    {n.body && (
                      <div className="text-xs text-muted-foreground mt-0.5 line-clamp-2">
                        {n.body}
                      </div>
                    )}
                    <div className="text-[10px] text-muted-foreground/60 mt-1">
                      <When iso={n.created_at} relative />
                    </div>
                  </div>

                  {/* Actions */}
                  <div className="flex items-center gap-0.5 shrink-0">
                    {!n.read && (
                      <button
                        className="p-1 rounded hover:bg-accent text-muted-foreground hover:text-foreground"
                        title="Mark as read"
                        onClick={(e) => {
                          e.stopPropagation();
                          onMarkRead(n.id);
                        }}
                      >
                        <Check className="w-3 h-3" />
                      </button>
                    )}
                    <button
                      className="p-1 rounded hover:bg-destructive/10 text-muted-foreground hover:text-destructive"
                      title="Delete"
                      onClick={(e) => {
                        e.stopPropagation();
                        onDelete(n.id);
                      }}
                    >
                      <Trash2 className="w-3 h-3" />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
}
