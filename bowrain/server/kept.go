package server

import (
	"crypto/sha256"
	"sync"
	"time"
)

// keptLimits is how much a server keeps of one kind of thing.
type keptLimits struct {
	// all is how many bytes everything kept may take, and one how many of them
	// one key may, so the largest leaves room for others.
	all, one int
	// unused is how long something stays that nobody asks for.
	unused time.Duration
}

// kept is what a server has read and holds on to, so that it need not read it
// again: whoever asks finds out whether it still holds, since it says nothing
// about that. What is kept is shared, so nobody may change it. It stays within
// its limits by dropping what is longest without use. Its zero value is ready to
// use.
type kept[K comparable, V any] struct {
	mu   sync.Mutex
	sets map[K]*keptSet[V]
	size int
}

type keptSet[V any] struct {
	what V
	size int
	used time.Time
	end  *time.Timer
}

// of is what is kept under key, and whether there is anything.
func (k *kept[K, V]) of(key K) (what V, ok bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	set := k.sets[key]
	if set == nil {
		return what, false
	}
	set.used = time.Now()
	return set.what, true
}

// keepWithin keeps what under key, in the place of what is there, and reports
// whether it did. It keeps nothing that takes more than one key's share, and
// what was there before goes all the same.
func (k *kept[K, V]) keepWithin(limits keptLimits, key K, what V, size int) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropHeld(key)
	if size > limits.one {
		return false
	}
	for k.size+size > limits.all {
		var oldest K
		var used time.Time
		for other, set := range k.sets {
			if used.IsZero() || set.used.Before(used) {
				oldest, used = other, set.used
			}
		}
		k.dropHeld(oldest)
	}
	if k.sets == nil {
		k.sets = map[K]*keptSet[V]{}
	}
	set := &keptSet[V]{what: what, size: size, used: time.Now()}
	set.end = time.AfterFunc(limits.unused, func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.sets[key] != set {
			return // it was replaced while this waited for the lock
		}
		if left := limits.unused - time.Since(set.used); left > 0 {
			set.end.Reset(left)
			return
		}
		k.dropHeld(key)
	})
	k.sets[key], k.size = set, k.size+size
	return true
}

// drop forgets what is kept under key.
func (k *kept[K, V]) drop(key K) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropHeld(key)
}

// dropWhere forgets what is kept under each key that gone is true for.
func (k *kept[K, V]) dropWhere(gone func(K) bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key := range k.sets {
		if gone(key) {
			k.dropHeld(key)
		}
	}
}

// dropHeld is drop for a caller that holds the lock.
func (k *kept[K, V]) dropHeld(key K) {
	if set := k.sets[key]; set != nil {
		set.end.Stop()
		delete(k.sets, key)
		k.size -= set.size
	}
}

// position identifies the state that something was read in. Every change of that
// state gives another position.
type position [sha256.Size]byte

// keptAt is kept for what holds as long as one position does. A caller reads the
// position for each request, so what another server changes counts at the next
// request too. Its zero value is ready to use.
type keptAt[K comparable, V any] struct{ kept kept[K, atPosition[V]] }

type atPosition[V any] struct {
	at   position
	what V
}

// of is what is kept under key, where it was read at the position at.
func (k *keptAt[K, V]) of(key K, at position) (what V, ok bool) {
	held, ok := k.kept.of(key)
	if !ok || held.at != at {
		return what, false
	}
	return held.what, true
}

// keepWithin keeps what under key as read at the position at (kept.keepWithin).
func (k *keptAt[K, V]) keepWithin(limits keptLimits, key K, at position, what V, size int) bool {
	return k.kept.keepWithin(limits, key, atPosition[V]{at: at, what: what}, size)
}
