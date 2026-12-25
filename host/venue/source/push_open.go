package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// The commit endpoint answers a push with 202 Accepted and a push id, and
// hands the work to a worker. So the 202 says "received", and only the worker
// says "stored": it can refuse a bad chunk hash, a term or a kapi.yaml that
// another push changed first, and then nothing of the push lands. A push
// therefore waits for the worker, and the checkout counts what it sent as sent
// only once the venue applied it. Until then the push is open: its id and what
// it sent are on record in the sync cache (bproject.OpenPush), so a push that
// was interrupted, or that outlasted the wait, can be asked about later.

// ingestWait bounds how a push waits for the venue to apply it.
type ingestWait struct {
	// apply is how long a push waits for a venue that says it is applying it.
	apply time.Duration
	// unlisted is how long it waits for the venue to list the push at all.
	unlisted time.Duration
	// silent is how long the venue may leave the question unanswered, as it
	// does while it restarts.
	silent time.Duration
	// notice is how long the wait lasts before PushOptions.Waiting hears of it.
	notice time.Duration
	// first is how soon the push asks again. Each later question waits twice
	// as long as the one before, up to pollEvery.
	first time.Duration
}

var defaultIngestWait = ingestWait{
	apply:    15 * time.Minute,
	unlisted: 6 * time.Second,
	silent:   time.Minute,
	notice:   3 * time.Second,
	first:    150 * time.Millisecond,
}

// PushNotAppliedError is a push the venue accepted and then did not apply.
// Nothing of it was stored.
type PushNotAppliedError struct {
	ID string
	// Reason is why, as the venue recorded it, "" when it gave none.
	Reason string
}

func (e *PushNotAppliedError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("push %s was accepted but the server failed to apply it. Nothing of it was stored", e.ID)
	}
	return fmt.Sprintf("push %s was not applied: %s. Nothing of it was stored", e.ID, strings.TrimSuffix(e.Reason, "."))
}

// confirmIngest waits until the venue has applied a committed push, and says
// what it did. It returns a *PushNotAppliedError when the venue did not apply
// it, IngestQueued when the venue is still applying it at the end of the wait,
// and IngestUnknown when the venue cannot be asked: being unable to ask is not
// a failure, and refusing the push would refuse one that worked.
func (c *Connector) confirmIngest(ctx context.Context, pushID string, opts venueconn.PushOptions) (string, *venue.PushGovernance, venue.PushParts, error) {
	var none venue.PushParts
	// The unchanged sentinel is the init fast path's: nothing was committed, so
	// there is no job and nothing to confirm.
	if c.client == nil || pushID == "" || pushID == apiclient.PushUnchanged {
		return "", nil, none, nil
	}
	wait := c.ingestWait
	if wait == (ingestWait{}) {
		wait = defaultIngestWait
	}
	waiting := opts.Waiting
	began := time.Now()
	answered := began
	over := func() bool { return !opts.Until.IsZero() && !time.Now().Before(opts.Until) }
	for interval := wait.first; ; interval = min(2*interval, pollEvery(time.Since(began))) {
		st, err := c.client.PushStatus(ctx, pushID)
		if err == nil {
			answered = time.Now()
		}
		switch {
		case err != nil:
			if ctx.Err() == nil && (refusesToAnswer(err) || time.Since(answered) >= wait.silent || over()) {
				return venueconn.IngestUnknown, nil, none, nil //nolint:nilerr // a venue that cannot be asked is unknown, not failed
			}
		case notApplied(st):
			return "", nil, none, &PushNotAppliedError{ID: pushID, Reason: st.Reason}
		case st.Completed > 0:
			return venueconn.IngestApplied, st.Governance, venue.PushParts{Terms: st.Terms, Ledger: st.Ledger, VoiceLeft: st.VoiceLeft,
				Retired: st.Retired, Returned: st.Returned, Outside: st.Outside}, nil
		case st.Total == 0:
			if time.Since(began) >= wait.unlisted || over() {
				return venueconn.IngestUnknown, st.Governance, none, nil
			}
		default:
			if waiting != nil && time.Since(began) >= wait.notice {
				waiting(pushID)
				waiting = nil
			}
			if time.Since(began) >= wait.apply || over() {
				return venueconn.IngestQueued, st.Governance, none, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", nil, none, fmt.Errorf(
				"stopped waiting for the server, which has push %s and may still apply it. `kapi status` shows what became of it: %w",
				pushID, ctx.Err())
		case <-time.After(interval):
		}
	}
}

// pollEvery is how often a push that has waited this long asks again.
func pollEvery(waited time.Duration) time.Duration {
	if waited < time.Minute {
		return time.Second
	}
	return 5 * time.Second
}

// notApplied reports that the venue did not apply a push. The push's own job
// is the first one created for its id. Translation jobs join it under the same
// id only once it landed, so a failed job with none completed is the push's
// own, and any completed job means the push landed.
func notApplied(st *apiclient.PushStatusResponse) bool { return st.Failed > 0 && st.Completed == 0 }

// refusesToAnswer reports an answer that asking again does not change, such as
// a venue that does not know the endpoint.
func refusesToAnswer(err error) bool {
	st, ok := errors.AsType[*apiclient.StatusError](err)
	return ok && st.StatusCode >= 400 && st.StatusCode < 500 &&
		st.StatusCode != http.StatusRequestTimeout && st.StatusCode != http.StatusTooManyRequests
}

// openPush puts a push the venue accepted on record, with what it sent. A
// preview sends to an overlay, which the sync cache does not describe.
func (c *Connector) openPush(ctx context.Context, pushID string, hashes map[string]map[string]string) {
	if c.preview || pushID == "" || pushID == apiclient.PushUnchanged {
		return
	}
	c.cache.OpenPush = &bproject.OpenPush{ID: pushID, SentAt: time.Now().UTC(), Files: sentFiles(hashes, nil, nil)}
	c.noteDestination()
	if err := c.saveSyncState(ctx); err != nil {
		// The push itself is under way, and its end records it too.
		slog.WarnContext(ctx, "could not record the push before waiting for it", "push", pushID, "error", err)
	}
}

// noteDestination records the server and the project the sync cache describes.
func (c *Connector) noteDestination() {
	c.cache.ServerURL = c.project.Recipe.Server.ServerURL()
	c.cache.ProjectID = c.project.Recipe.Server.ProjectID()
	c.cache.Workspace = recipeWorkspaceFor(c.project.Recipe.Server, c.cache.ServerURL, c.cache.ProjectID)
}

// pushStopped records how a push ended that has no outcome to report, and
// returns err. One the venue did not apply keeps the reason. One that was
// interrupted stays open, and claims nothing about the governance it carried
// (recordGovernanceAfterPush), because the venue may still apply it.
func (c *Connector) pushStopped(ctx context.Context, pushID string, err error) error {
	if failed, ok := errors.AsType[*PushNotAppliedError](err); ok {
		if p := c.cache.OpenPush; p == nil || p.ID != pushID {
			return err
		}
		c.closeFailed(failed.Reason)
	} else if !c.preview {
		c.recordGovernanceAfterPush(ctx, pushID, venueconn.IngestUnknown, nil)
	}
	return errors.Join(err, c.saveSyncState(context.WithoutCancel(ctx)))
}

// closeFailed keeps the open push as one the venue did not apply.
func (c *Connector) closeFailed(reason string) {
	p := *c.cache.OpenPush
	p.Files, p.Failed = nil, reason
	if p.Failed == "" {
		p.Failed = "the server failed to apply it"
	}
	c.cache.OpenPush = &p
}

// SettleOpenPush asks the venue what became of the push this checkout has not
// seen applied and records the answer. It returns nil when there is no such
// push, and when the venue has applied it, which then counts as sent.
func (c *Connector) SettleOpenPush(ctx context.Context) (*venueconn.OpenPush, error) {
	p := c.cache.OpenPush
	if p == nil {
		return nil, nil
	}
	out := &venueconn.OpenPush{ID: p.ID, State: venueconn.IngestUnknown, SentAt: p.SentAt.Format(time.RFC3339)}
	if p.Failed != "" {
		out.State, out.Reason = venueconn.IngestFailed, p.Failed
		return out, nil
	}
	if c.client == nil {
		return out, nil
	}
	st, err := c.client.PushStatus(ctx, p.ID)
	switch {
	case err != nil:
		return out, nil //nolint:nilerr // the venue could not be asked, which out says
	case st.Completed > 0:
		c.noteSent(p.Files)
		return nil, c.saveSyncState(ctx)
	case st.Total > 0 && !notApplied(st):
		out.State = venueconn.IngestQueued
		return out, nil
	case st.Total == 0:
		c.closeFailed("the server holds no record of it")
	default:
		c.closeFailed(st.Reason)
	}
	out.State, out.Reason = venueconn.IngestFailed, c.cache.OpenPush.Failed
	return out, c.saveSyncState(ctx)
}

// noteAllSent closes the open push when a push of the whole project finds
// nothing to send: the venue's tree holds everything the open push sent.
func (c *Connector) noteAllSent(ctx context.Context, hashes map[string]map[string]string) error {
	if c.cache.OpenPush == nil {
		return nil
	}
	c.noteSent(sentFiles(hashes, nil, nil))
	return c.saveSyncState(ctx)
}

// noteSent records files as sent and closes the open push.
func (c *Connector) noteSent(files map[string]*bproject.FileCache) {
	c.cache.OpenPush = nil
	for name, sent := range files {
		fc := c.cache.Files[name]
		if fc == nil {
			fc = &bproject.FileCache{}
			c.cache.Files[name] = fc
		}
		if fc.Blocks == nil {
			fc.Blocks = map[string]string{}
		}
		maps.Copy(fc.Blocks, sent.Blocks)
		if len(sent.Assets) == 0 {
			continue
		}
		if fc.Assets == nil {
			fc.Assets = map[string]string{}
		}
		maps.Copy(fc.Assets, sent.Assets)
	}
}

// sentFiles is what a push sent, by file: the hash of each text and of each
// asset, less the assets that failed to upload. A hash recorded for one of
// those would tell the next push the venue has it, and its image would stay
// missing from the translated page.
func sentFiles(blocks, assets map[string]map[string]string, failed map[string]map[string]bool) map[string]*bproject.FileCache {
	out := make(map[string]*bproject.FileCache, len(blocks))
	for name, hashes := range blocks {
		out[name] = &bproject.FileCache{Blocks: hashes}
	}
	for name, keys := range assets {
		if out[name] == nil {
			out[name] = &bproject.FileCache{Blocks: map[string]string{}}
		}
		sent := map[string]string{}
		for id, key := range keys {
			if !failed[name][id] {
				sent[id] = key
			}
		}
		out[name].Assets = sent
	}
	return out
}
