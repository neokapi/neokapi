package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

const (
	// keptWordingsFor is how long the wordings of a project answer for it after
	// they were read. Longer than a pull of many files takes.
	keptWordingsFor = 5 * time.Minute
	// maxProjectWordings is how many translations into one language are searched.
	// They take 8 bytes each.
	maxProjectWordings = 1_000_000
	// maxKeptWordings is how many bytes the wordings of all projects may take.
	maxKeptWordings = 32 << 20
	// wordingsReadTime is how long one read of a project's wordings may take.
	wordingsReadTime = 3 * time.Minute
	// wordingsWait is how long a request waits for one. A load balancer gives up
	// on a request after a minute.
	wordingsWait = 40 * time.Second
)

// errWordingsPending is a request that waited for the wordings of a project as
// long as it may. The read goes on, and the next request finds its answer.
var errWordingsPending = errors.New("the server is still reading the project's translations")

// translationsInto names the translations of a project into one language.
type translationsInto struct{ project, language string }

// wordingSet is every wording that the texts of a project have had as their
// translation into one language. Nobody changes it.
type wordingSet struct {
	// hashes are the first 8 bytes of each wording's hash, in order.
	hashes []uint64
	// partial says that the project has more translations than are read, so
	// hashes is empty and says nothing.
	partial bool
	read    time.Time
}

// had reports whether the set has the wording with hash.
func (s *wordingSet) had(hash uint64) bool {
	_, found := slices.BinarySearch(s.hashes, hash)
	return found
}

// projectWordings finds a wording in all of a project. A pull asks for every file
// it writes, and nothing indexes the translations by their words, so one read
// answers everybody who asks within keptWordingsFor. A wording stored since then
// is missed. Its zero value is ready to use.
type projectWordings struct {
	reads sharedReads[*wordingSet]
	kept  kept[translationsInto, *wordingSet]
}

// of answers with the wordings of texts, from each when none that is new enough
// is kept. The read outlives a caller that gives up.
func (w *projectWordings) of(ctx context.Context, texts translationsInto, each func(context.Context, func(string) error) error) (*wordingSet, error) {
	if set, ok := w.kept.of(texts); ok && time.Since(set.read) < keptWordingsFor {
		return set, nil
	}
	type answer struct {
		set *wordingSet
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		set, _, err := w.reads.do(context.WithoutCancel(ctx), texts.project+" "+texts.language, func(ctx context.Context) (*wordingSet, error) {
			reading, cancel := context.WithTimeout(ctx, wordingsReadTime)
			defer cancel()
			set, err := readWordings(reading, texts, each)
			if err == nil {
				w.kept.keepWithin(keptLimits{all: maxKeptWordings, one: maxProjectWordings * 8, unused: keptWordingsFor}, texts, set, len(set.hashes)*8)
			}
			return set, err
		})
		answered <- answer{set, err}
	}()
	wait := time.NewTimer(wordingsWait)
	defer wait.Stop()
	select {
	case a := <-answered:
		return a.set, a.err
	case <-wait.C:
		return nil, errWordingsPending
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// errTooManyWordings ends the read of a project with more than are searched.
var errTooManyWordings = errors.New("too many translations")

func readWordings(ctx context.Context, texts translationsInto, each func(context.Context, func(string) error) error) (*wordingSet, error) {
	set := &wordingSet{read: time.Now()}
	n := 0
	err := each(ctx, func(text string) error {
		if n++; n > maxProjectWordings {
			return errTooManyWordings
		}
		hash, _ := wordingPrefix(venue.WordingHash(text))
		set.hashes = append(set.hashes, hash)
		return nil
	})
	if errors.Is(err, errTooManyWordings) {
		slog.WarnContext(ctx, "too many translations to search for a wording, so a pull keeps the wording of a text that moved",
			"project", texts.project, "language", texts.language, "limit", maxProjectWordings)
		return &wordingSet{partial: true, read: set.read}, nil
	}
	if err != nil {
		return nil, err
	}
	slices.Sort(set.hashes)
	set.hashes = slices.Clip(slices.Compact(set.hashes))
	slog.InfoContext(ctx, "read the translations of a project to search them for wordings",
		"project", texts.project, "language", texts.language, "translations", n, "ms", time.Since(set.read).Milliseconds())
	return set, nil
}

// wordingPrefix is the first 8 bytes of a venue.WordingHash, and whether hash is
// one.
func wordingPrefix(hash string) (uint64, bool) {
	if len(hash) != 64 {
		return 0, false
	}
	prefix, err := strconv.ParseUint(hash[:16], 16, 64)
	return prefix, err == nil
}

// neverHad reports the positions in asked of the wordings that no text of the
// project ever had as its translation into language. What the text itself had is
// read now, and what the other texts had from what is kept of the project.
func (w *projectWordings) neverHad(ctx context.Context, reader store.WordingReader, projectID, language string, asked []venue.AskedWording) ([]int, error) {
	had, err := reader.HadWordings(ctx, projectID, "", language, asked)
	if err != nil {
		return nil, err
	}
	never := newAt(had)
	if len(never) == 0 {
		return never, nil
	}
	set, err := w.of(ctx, translationsInto{projectID, language}, func(ctx context.Context, fn func(string) error) error {
		return reader.EachWording(ctx, projectID, language, fn)
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(never, func(i int) bool {
		hash, _ := wordingPrefix(asked[i].Hash)
		return set.had(hash)
	}), nil
}

// newAt lists the positions of the wordings that had is false for.
func newAt(had []bool) []int {
	never := []int{}
	for i, is := range had {
		if !is {
			never = append(never, i)
		}
	}
	return never
}
