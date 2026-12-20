package event

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/redis/go-redis/v9"
)

// How the stream is kept bounded.
//
// Each bus trims the stream on a timer, below the slowest group's position:
// the lowest last-delivered id or oldest pending entry of any group. What lies
// below has been read and acknowledged by every group. A dead consumer's
// pending entries are redelivered to the group's live members
// (reclaimStranded), so they hold the position only while the group has none.
//
// Every append also carries an approximate MAXLEN at eventStreamHardCap: the
// backstop for a group that stops reading or a trim that keeps failing. The
// trimmer logs an error before the cap is reached.

// The trimmer's settings.
const (
	// defaultTrimInterval is how often a bus trims the stream.
	defaultTrimInterval = 15 * time.Second
	// eventStreamHardCap is the length past which entries are dropped even
	// though a group has not read them. Ordinary traffic stays far below it;
	// a prod node (cache.t4g.micro, 0.5 GiB) holds it with room to spare at
	// about a kilobyte an entry.
	eventStreamHardCap = 200_000
	// trimTimeout bounds one trim's round trips.
	trimTimeout = 10 * time.Second
)

// nearCap is the stream length at which the trimmer reports that the hard cap
// is close: four fifths of it.
func nearCap(hardCap int64) int64 { return hardCap / 5 * 4 }

// runTrimmer trims the stream every interval until ctx ends.
func (b *RedisEventBus) runTrimmer(ctx context.Context, interval time.Duration) {
	defer close(b.trimDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := observe.Contain(ctx, "event stream trim", func() error {
				_, err := b.trimStream(ctx)
				return err
			}); err != nil && ctx.Err() == nil {
				b.reports.failed("trim", "redis-event-bus: trim error", err)
				continue
			}
			b.reports.cleared("trim", "redis-event-bus: trim error")
		}
	}
}

// trimResult says what one trim did: the floor it trimmed below, the entries
// it removed under the floor, the entries the hard cap removed that some group
// had not read, and the stream's length afterwards.
type trimResult struct {
	floor      string
	holder     string
	trimmed    int64
	capDropped int64
	length     int64
}

// trimStream removes the entries every consumer group has read and
// acknowledged, then enforces the hard cap. The cap is enforced whether or not
// the first step worked, so a floor that cannot be read never leaves the stream
// unbounded.
func (b *RedisEventBus) trimStream(parent context.Context) (trimResult, error) {
	ctx, cancel := context.WithTimeout(parent, trimTimeout)
	defer cancel()
	res, floorErr := b.trimFloor(ctx)
	capErr := b.enforceCap(ctx, &res)
	return res, errors.Join(floorErr, capErr)
}

// trimBelowFloor is the first step of a trim: it removes what every consumer
// group has read, or with no group a history longer than eventStreamMaxLen.
func (b *RedisEventBus) trimBelowFloor(ctx context.Context) (trimResult, error) {
	var res trimResult
	groups, err := b.client.XInfoGroups(ctx, b.stream).Result()
	if err != nil {
		if isNoStream(err) {
			return res, nil
		}
		return res, err
	}
	if len(groups) == 0 {
		// No group reads the stream, only tail readers, which never read
		// behind the head. Keep a short history for them.
		n, err := b.client.XTrimMaxLenApprox(ctx, b.stream, eventStreamMaxLen, 0).Result()
		res.trimmed = n
		return res, err
	}

	for _, g := range groups {
		low := g.LastDeliveredID
		if g.Pending > 0 {
			p, err := b.client.XPending(ctx, b.stream, g.Name).Result()
			if err != nil {
				return res, err
			}
			if p.Count > 0 && compareStreamIDs(p.Lower, low) < 0 {
				low = p.Lower
			}
		}
		if res.floor == "" || compareStreamIDs(low, res.floor) < 0 {
			res.floor, res.holder = low, g.Name
		}
	}
	// MINID keeps every entry at or above the floor. The approximate form
	// removes only whole internal nodes below it, so it may keep a few
	// entries it could have removed, and never removes one at or above it.
	n, err := b.client.XTrimMinIDApprox(ctx, b.stream, res.floor, 0).Result()
	if err != nil {
		return res, err
	}
	res.trimmed = n
	return res, nil
}

// enforceCap is the second step of a trim: it records the stream's length,
// reports a length near the hard cap, and trims a stream past the cap down to
// it, counting what that drops.
func (b *RedisEventBus) enforceCap(ctx context.Context, res *trimResult) error {
	length, err := b.client.XLen(ctx, b.stream).Result()
	if err != nil {
		return err
	}
	observe.EventStreamLength.Set(float64(length))
	res.length = length
	if length >= nearCap(b.hardCap) {
		slog.Error("redis-event-bus: stream is near its hard cap; past the cap, entries a consumer group has not read are dropped",
			"stream", b.stream, "length", length, "cap", b.hardCap,
			"holding_group", res.holder, "group_position", res.floor)
	}
	if length <= b.hardCap {
		return nil
	}
	dropped, err := b.client.XTrimMaxLen(ctx, b.stream, b.hardCap).Result()
	if err != nil {
		return err
	}
	res.capDropped = dropped
	res.length = length - dropped
	observe.EventStreamLength.Set(float64(res.length))
	observe.EventStreamCapDroppedTotal.Add(float64(dropped))
	slog.Error("redis-event-bus: stream reached its hard cap; entries a consumer group has not read were trimmed and are lost",
		"stream", b.stream, "cap", b.hardCap, "dropped", dropped,
		"holding_group", res.holder, "group_position", res.floor)
	return nil
}

// isNoStream reports whether err says the stream does not exist yet.
func isNoStream(err error) bool {
	return err != nil && !errors.Is(err, redis.Nil) && strings.Contains(err.Error(), "no such key")
}

// compareStreamIDs orders two stream entry ids ("ms-seq"). An id that does not
// parse sorts first, so a trim never moves past it.
func compareStreamIDs(a, b string) int {
	am, as, aok := parseStreamID(a)
	bm, bs, bok := parseStreamID(b)
	switch {
	case !aok && !bok:
		return 0
	case !aok:
		return -1
	case !bok:
		return 1
	case am != bm:
		if am < bm {
			return -1
		}
		return 1
	case as != bs:
		if as < bs {
			return -1
		}
		return 1
	}
	return 0
}

func parseStreamID(id string) (ms, seq uint64, ok bool) {
	msPart, seqPart, found := strings.Cut(id, "-")
	if !found {
		return 0, 0, false
	}
	ms, err := strconv.ParseUint(msPart, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	seq, err = strconv.ParseUint(seqPart, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return ms, seq, true
}
