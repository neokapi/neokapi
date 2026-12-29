package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
)

// wordingStore has had the wordings in had, and counts the reads of them all.
// during, if set, runs in the middle of each.
type wordingStore struct {
	had    []string
	own    map[string]bool
	reads  atomic.Int32
	during func(context.Context) error
}

func (s *wordingStore) HadWordings(_ context.Context, _, _, _ string, asked []venue.AskedWording) ([]bool, error) {
	had := make([]bool, len(asked))
	for i, a := range asked {
		had[i] = s.own[a.Hash]
	}
	return had, nil
}

func (s *wordingStore) EachWording(ctx context.Context, _, _ string, fn func(string) error) error {
	s.reads.Add(1)
	if s.during != nil {
		if err := s.during(ctx); err != nil {
			return err
		}
	}
	for _, text := range s.had {
		if err := fn(text); err != nil {
			return err
		}
	}
	return nil
}

func askedFor(texts ...string) []venue.AskedWording {
	var asked []venue.AskedWording
	for _, text := range texts {
		asked = append(asked, venue.AskedWording{Item: "en.json", Unit: "a", Hash: venue.WordingHash(text)})
	}
	return asked
}

func TestProjectWordings_OneReadForEveryFileOfAPull(t *testing.T) {
	st := &wordingStore{had: []string{"Lagre", "Avbryt", " Avbryt "}, own: map[string]bool{venue.WordingHash("Eget"): true}}
	var words projectWordings
	for range 50 {
		never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Forkast", "Avbryt", "Eget", "Kast"))
		require.NoError(t, err)
		assert.Equal(t, []int{0, 3}, never)
	}
	assert.EqualValues(t, 1, st.reads.Load())

	never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Eget"))
	require.NoError(t, err)
	assert.Empty(t, never)
	_, err = words.neverHad(t.Context(), st, "p", "fr", askedFor("Forkast"))
	require.NoError(t, err)
	_, err = words.neverHad(t.Context(), st, "q", "nb", askedFor("Forkast"))
	require.NoError(t, err)
	assert.EqualValues(t, 3, st.reads.Load(), "another language and another project are read for themselves")
}

func TestProjectWordings_ReadsNothingForWhatTheTextHad(t *testing.T) {
	st := &wordingStore{own: map[string]bool{venue.WordingHash("Eget"): true}}
	var words projectWordings
	never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Eget", "Eget"))
	require.NoError(t, err)
	assert.Empty(t, never)
	assert.Zero(t, st.reads.Load())
}

// A request that waited as long as it may leaves the read going, and the ones
// after it start no other.
func TestProjectWordings_TheNextRequestGetsTheAnswerOfASlowRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &wordingStore{had: []string{"Avbryt"}, during: func(context.Context) error { time.Sleep(wordingsWait + 10*time.Second); return nil }}
		var words projectWordings
		leaves := make(chan error, 1)
		go func() {
			gone, leave := context.WithTimeout(t.Context(), time.Second)
			defer leave()
			_, err := words.neverHad(gone, st, "p", "nb", askedFor("Kast"))
			leaves <- err
		}()
		_, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Kast"))
		require.ErrorIs(t, err, errWordingsPending)
		require.ErrorIs(t, <-leaves, context.DeadlineExceeded)
		never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Kast", "Avbryt"))
		require.NoError(t, err)
		assert.Equal(t, []int{0}, never)
		assert.EqualValues(t, 1, st.reads.Load())
	})
}

func TestProjectWordings_AreReadAgainAfterAWhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &wordingStore{had: []string{"Avbryt"}}
		var words projectWordings
		ask := func() []int {
			never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Forkast"))
			require.NoError(t, err)
			return never
		}
		assert.Equal(t, []int{0}, ask())
		st.had = append(st.had, "Forkast")
		// Being asked for does not keep an old answer longer.
		for range 4 {
			time.Sleep(keptWordingsFor/4 - time.Second)
			assert.Equal(t, []int{0}, ask())
		}
		time.Sleep(4 * time.Second)
		assert.Empty(t, ask())
		assert.EqualValues(t, 2, st.reads.Load())
	})
}

func TestProjectWordings_AFailedReadIsNotKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := errors.New("broken")
		st := &wordingStore{had: []string{"Avbryt"}, during: func(context.Context) error { return broken }}
		var words projectWordings
		_, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Kast"))
		require.ErrorIs(t, err, broken)

		st.during = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		start := time.Now()
		for err = errWordingsPending; errors.Is(err, errWordingsPending); {
			_, err = words.neverHad(t.Context(), st, "p", "nb", askedFor("Kast"))
		}
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, wordingsReadTime, time.Since(start), "a read ends by itself")

		st.during = nil
		never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("Kast"))
		require.NoError(t, err)
		assert.Equal(t, []int{0}, never)
	})
}

// A project with more translations than are searched is not read again and again.
// The text's own history answers for it, and the wording of a text that moved
// counts as one the server never had.
func TestProjectWordings_OfAVeryLargeProject(t *testing.T) {
	st := &wordingStore{had: make([]string, maxProjectWordings+1)}
	var words projectWordings
	for range 3 {
		never, err := words.neverHad(t.Context(), st, "p", "nb", askedFor("", "Kast"))
		require.NoError(t, err)
		assert.Equal(t, []int{0, 1}, never)
	}
	assert.EqualValues(t, 1, st.reads.Load())
	set, ok := words.kept.of(translationsInto{"p", "nb"})
	require.True(t, ok)
	assert.True(t, set.partial)
	assert.Empty(t, set.hashes)
}
