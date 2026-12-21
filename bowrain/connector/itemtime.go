package connector

import (
	"log/slog"
	"time"
)

// itemTime parses the time an external API says an item last changed, for
// ContentItem.LastChanged. The value is shown with the item, and no sync
// decision reads it. An empty value is the zero time, which reads as unknown.
// A value that does not parse is also the zero time, and is logged with the
// connector and the item, so a changed API format is visible in the logs.
func itemTime(connector, item, layout, value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(layout, value)
	if err != nil {
		slog.Warn("connector: unparseable last-changed time; leaving it unknown",
			"connector", connector, "item", item, "value", value, "error", err)
		return time.Time{}
	}
	return t
}
