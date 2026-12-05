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
// A publish appends with no cap. Each bus trims the stream on a timer,
// below the slowest group's position: the lowest last-delivered id of any
// group, or the oldest entry still pending in one. Every group has read and
// acknowledged what lies below, so the trim loses nothing, and concurrent trims
// from several processes agree.
//
// A group that stops reading holds that position, and the stream grows to
// eventStreamHardCap. A trim at the cap drops entries a group has not read, so
// it logs an error naming the group and counts the loss
// (observe.EventStreamCapDroppedTotal).

// The trimmer's settings.
const (
	// defaultTrimInterval is how often a bus trims the stream.
	defaultTrimInterval = 15 * time.Second
	// eventStreamHardCap is the length past which the stream is trimmed even
	// though a group has not read what is trimmed. A day's ordinary traffic is
	// far below it; a prod node (cache.t4g.micro, 0.5 GiB) holds it with room
	// to spare at about a kilobyte an entry.
	eventStreamHardCap = 200_000
	// trimTimeout bounds one trim's round trips.
	trimTimeout = 10 * time.Second
)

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
			if _, err := b.trimStream(ctx); err != nil && ctx.Err() == nil {
				b.reports.failed("trim", "redis-event-bus: trim error", err)
				continue
			}
			b.reports.cleared("trim", "redis-event-bus: trim error")
		}
	}
}

// trimResult says what one trim did: the floor it trimmed below, the entries
// it removed under the floor, and the entries the hard cap removed that some
// group had not read.
type trimResult struct {
	floor      string
	trimmed    int64
	capDropped int64
}

// trimStream removes the entries every consumer group has read and
// acknowledged, then enforces the hard cap.
func (b *RedisEventBus) trimStream(parent context.Context) (trimResult, error) {
	ctx, cancel := context.WithTimeout(parent, trimTimeout)
	defer cancel()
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
		// behind the head. Keep a short history for them, as before.
		n, err := b.client.XTrimMaxLenApprox(ctx, b.stream, eventStreamMaxLen, 0).Result()
		res.trimmed = n
		return res, err
	}

	floor, holder := "", ""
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
		if floor == "" || compareStreamIDs(low, floor) < 0 {
			floor, holder = low, g.Name
		}
	}
	res.floor = floor
	// MINID keeps every entry at or above the floor. The approximate form
	// removes only whole internal nodes below it, so it may keep a few
	// entries it could have removed, and never removes one at or above it.
	n, err := b.client.XTrimMinIDApprox(ctx, b.stream, floor, 0).Result()
	if err != nil {
		return res, err
	}
	res.trimmed = n

	length, err := b.client.XLen(ctx, b.stream).Result()
	if err != nil {
		return res, err
	}
	if length <= b.hardCap {
		return res, nil
	}
	dropped, err := b.client.XTrimMaxLen(ctx, b.stream, b.hardCap).Result()
	if err != nil {
		return res, err
	}
	res.capDropped = dropped
	observe.EventStreamCapDroppedTotal.Add(float64(dropped))
	slog.Error("redis-event-bus: stream reached its hard cap; entries a consumer group has not read were trimmed and are lost",
		"stream", b.stream, "cap", b.hardCap, "dropped", dropped,
		"holding_group", holder, "group_position", floor)
	return res, nil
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
