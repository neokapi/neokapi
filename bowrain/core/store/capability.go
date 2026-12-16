package store

// Capability finds the optional capability T of a content store through the
// decorators stacked on it, each of which names the store it wraps with
// Unwrap. The store at the bottom of the stack decides whether the capability
// exists: a decorator forwards every capability of the real store, so its
// method set holds T even over a store that lacks it, and that store answers
// false here. When the bottom store has T, the outermost store that
// implements T answers, so a decorator sees the calls it forwards.
func Capability[T any](s any) (T, bool) {
	var (
		found T
		ok    bool
	)
	for s != nil {
		if c, has := s.(T); has && !ok {
			found, ok = c, true
		}
		inner, wraps := s.(interface{ Unwrap() ContentStore })
		if !wraps {
			if _, has := s.(T); has {
				return found, ok
			}
			break
		}
		next := inner.Unwrap()
		if next == nil {
			break
		}
		s = next
	}
	var zero T
	return zero, false
}
