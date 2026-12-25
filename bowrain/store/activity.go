package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/core/id"
)

// ActivityType classifies activities in the feed.
type ActivityType string

const (
	// Content lifecycle
	ActivityItemPushed      ActivityType = "item.pushed"
	ActivityItemPulled      ActivityType = "item.pulled"
	ActivityBlockTranslated ActivityType = "block.translated"
	ActivityBlockReviewed   ActivityType = "block.reviewed"
	ActivityBlockCommented  ActivityType = "block.commented"

	// Project management
	ActivityProjectCreated    ActivityType = "project.created"
	ActivityProjectUpdated    ActivityType = "project.updated"
	ActivityProjectDeleted    ActivityType = "project.deleted"
	ActivityCollectionCreated ActivityType = "collection.created"
	// ActivityRecipeChanged is a change to what a project declares: its
	// collections and their coordinates, its recipe-owned settings, its
	// target languages. Data carries the fields of event.RecipeChange.
	ActivityRecipeChanged ActivityType = "recipe.changed"
	ActivityLocaleAdded   ActivityType = "locale.added"
	ActivityMemberAdded   ActivityType = "member.added"
	ActivityMemberRemoved ActivityType = "member.removed"

	// Stream operations
	ActivityStreamCreated  ActivityType = "stream.created"
	ActivityStreamDeleted  ActivityType = "stream.deleted"
	ActivityStreamMerged   ActivityType = "stream.merged"
	ActivityStreamLocked   ActivityType = "stream.locked"
	ActivityStreamUnlocked ActivityType = "stream.unlocked"
	ActivityStreamTagged   ActivityType = "stream.tagged"

	// ActivityWorkTriedAgain is a person sending work that needed a person
	// back to the runs.
	ActivityWorkTriedAgain ActivityType = "work.tried_again"

	// ActivityWorkRechecked is a person asking for a stream's translations to
	// be held to the checks again.
	ActivityWorkRechecked ActivityType = "work.rechecked"

	// ActivityWorkOlderPromptDecided is a person keeping, or asking to
	// translate again, the AI translations made with an older prompt.
	ActivityWorkOlderPromptDecided ActivityType = "work.older_prompt_decided"

	// Automation & AI
	ActivityFlowCompleted  ActivityType = "flow.completed"
	ActivityFlowFailed     ActivityType = "flow.failed"
	ActivityJobCompleted   ActivityType = "job.completed"
	ActivityJobFailed      ActivityType = "job.failed"
	ActivityExtractionDone ActivityType = "extraction.completed"

	// Quality
	ActivityGatePassed ActivityType = "gate.passed"
	ActivityGateFailed ActivityType = "gate.failed"
	ActivityVoiceDrift ActivityType = "voice.drift"

	// Review queue
	ActivityReviewAssigned ActivityType = "review.assigned"
	ActivityReviewDecided  ActivityType = "review.decided"
	// ActivityReviewSummary is the roll-up of one actor's review decisions
	// in one language and one hour of one project.
	ActivityReviewSummary ActivityType = "review.summary"

	// Knowledge graph (AD-021). The families are the feed's filter vocabulary:
	// `?types=` matches a prefix, so `concept` selects every concept.* entry,
	// and a surface spanning governed change lists changeset, review and pilot.
	ActivityConceptCreated         ActivityType = "concept.created"
	ActivityConceptUpdated         ActivityType = "concept.updated"
	ActivityConceptDeleted         ActivityType = "concept.deleted"
	ActivityConceptTermStatus      ActivityType = "concept.term.status_changed"
	ActivityConceptRelationAdded   ActivityType = "concept.relation.added"
	ActivityConceptRelationRemoved ActivityType = "concept.relation.removed"

	ActivityChangeSetOpened     ActivityType = "changeset.created"
	ActivityChangeSetAbandoned  ActivityType = "changeset.abandoned"
	ActivityChangeSetSuperseded ActivityType = "changeset.superseded"

	ActivityPilotStarted ActivityType = "pilot.started"
	ActivityPilotStopped ActivityType = "pilot.stopped"

	ActivityObservationAdded ActivityType = "observation.added"
	ActivityCommentAdded     ActivityType = "comment.added"

	// Connectors
	ActivityConnectorSynced ActivityType = "connector.synced"
	ActivityConnectorFailed ActivityType = "connector.failed"

	// Tasks
	ActivityTaskCreated    ActivityType = "task.created"
	ActivityTaskCompleted  ActivityType = "task.completed"
	ActivityTaskReassigned ActivityType = "task.reassigned"

	// Versions
	ActivityVersionCreated ActivityType = "version.created"

	// Progress
	ActivityProgressMilestone ActivityType = "progress.milestone"

	// Context: a change to a project's context ledger, or a decision about a
	// voice rule or profile. Data carries the fields of event.ContextChange.
	ActivityContextChanged ActivityType = "context.changed"
)

// FeedKind is the project feed kind an activity belongs to. An activity with
// no kind is listed by the workspace feed and left out of the project feed.
type FeedKind string

// The project feed's kinds: a closed list.
const (
	FeedKindPush FeedKind = "push"
	// FeedKindConvergenceActivity is a stream's convergence activity over
	// one quiet period (#4398): the work its views did and the state the
	// stream reached.
	FeedKindConvergenceActivity FeedKind = "convergence_activity"
	// FeedKindConvergenceRun is the kind the same entries were filed under
	// before they described a stream; the rows filed so keep it. It is not
	// one of FeedKinds: the feed lists the two kinds as one, and a client
	// that does not know convergence_activity reads both as convergence_run.
	FeedKindConvergenceRun    FeedKind = "convergence_run"
	FeedKindReviewSummary     FeedKind = "review_summary"
	FeedKindRecipeChange      FeedKind = "recipe_change"
	FeedKindContextChange     FeedKind = "context_change"
	FeedKindChangeSet         FeedKind = "change_set"
	FeedKindCoverageMilestone FeedKind = "coverage_milestone"
)

// FeedKinds lists the project feed's kinds.
var FeedKinds = []FeedKind{
	FeedKindPush, FeedKindConvergenceActivity, FeedKindReviewSummary, FeedKindRecipeChange,
	FeedKindContextChange, FeedKindChangeSet, FeedKindCoverageMilestone,
}

// The actor kinds a feed entry names, in the vocabulary of
// optypes.ActorKind.
const (
	ActorKindPerson = "person"
	ActorKindAgent  = "agent"
	ActorKindTool   = "tool"
)

// Activity is an immutable record of something that happened. A roll-up row
// (Kind review_summary) is the exception: its counts grow as decisions in
// its hour arrive.
type Activity struct {
	ID string `json:"id"`
	// EventID is the bus event this entry records, when it came from one. It
	// makes a redelivered event file one line rather than a second copy.
	EventID     string            `json:"event_id,omitempty"`
	WorkspaceID string            `json:"workspace_id"`
	ProjectID   string            `json:"project_id,omitempty"`
	Stream      string            `json:"stream,omitempty"`
	ActorID     string            `json:"actor_id"`
	ActorName   string            `json:"actor_name"`
	Type        ActivityType      `json:"type"`
	EntityType  string            `json:"entity_type,omitempty"`
	EntityID    string            `json:"entity_id,omitempty"`
	Summary     string            `json:"summary"`
	Data        map[string]string `json:"data"`
	CreatedAt   time.Time         `json:"created_at"`

	// The project feed's fields. Kind is empty for a row outside it.
	Kind FeedKind `json:"kind,omitempty"`
	// ActorKind is person, agent or tool.
	ActorKind string `json:"actor_kind,omitempty"`
	// Session is the agent session behind the entry, when there is one.
	Session string `json:"session,omitempty"`
	// Locales are the languages the entry touches.
	Locales []string `json:"locales,omitempty"`
	// Coordinates is the point the entry sits at (brand, product, channel,
	// market).
	Coordinates map[string]string `json:"coordinates,omitempty"`
	// Counts are the entry's typed counts, keyed by what they count.
	Counts map[string]int `json:"counts,omitempty"`
}

// ActivityQuery defines filters for listing activities.
type ActivityQuery struct {
	// WorkspaceID is the id of the workspace. The recorder files a row under
	// it; the rows of an earlier version are filed under the workspace's key
	// (storekey), and the store reads both.
	WorkspaceID string
	ProjectID   string
	// ProjectIDs, when non-nil, lists only rows of these projects. An empty id
	// in it stands for the rows filed under no project. An empty, non-nil set
	// lists nothing.
	ProjectIDs []string
	Stream     string
	ActorID    string
	Type       string   // prefix match (e.g., "block" matches "block.*")
	Types      []string // if set, matches any of these prefixes (overrides Type)
	Since      time.Time
	// Until drops the rows filed at or after it.
	Until  time.Time
	Limit  int
	Cursor string // opaque; a previous page's NextCursor

	// The project feed's filters. FeedOnly lists only rows with a kind;
	// Kinds narrows them to some kinds.
	FeedOnly bool
	Kinds    []FeedKind
	// News leaves out the rows that tell a reader nothing: a run that drafted
	// nothing because everything is up to date or waits for a review, a push that
	// wrote no text, moved no file and sent nothing for review, and the steps of a
	// change set nobody else sees (opened, replaced by a newer one).
	News bool
	// Locale lists rows that touch this language.
	Locale string
	// Coordinates lists rows at every one of these axis values.
	Coordinates map[string]string
	ActorKind   string
}

// ErrInvalidActivityCursor reports a cursor that no List call returned.
var ErrInvalidActivityCursor = errors.New("activity cursor is not one this store returned")

// encodeActivityCursor names the last row of a page by (created_at, id).
// created_at alone cannot: several rows can share a timestamp, and paging
// strictly before it would skip the ones the page did not reach.
func encodeActivityCursor(a Activity) string {
	raw := a.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + a.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeActivityCursor(s string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", ErrInvalidActivityCursor
	}
	ts, rowID, ok := strings.Cut(string(raw), "|")
	if !ok || rowID == "" {
		return time.Time{}, "", ErrInvalidActivityCursor
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, "", ErrInvalidActivityCursor
	}
	return t, rowID, nil
}

// ofWorkspace renders the condition that a row belongs to the workspace with the
// id, and appends its arguments to args.
//
// A row is filed under the id of its workspace, and an older one under its key.
// A name can be the id of one workspace and the key of another one. A row under
// such a name belongs to the workspace of its project, and a row of no project
// belongs to neither.
func (s *ActivityStore) ofWorkspace(ctx context.Context, workspaceID string, ph func() string, args *[]any) (string, error) {
	key, err := storekey.Of(ctx, storekey.In(s.db), workspaceID)
	if errors.Is(err, storekey.ErrNoWorkspace) {
		return inClause("workspace_id", []string{workspaceID}, ph, args), nil
	}
	if err != nil {
		return "", err
	}
	var idShared, keyShared bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspaces WHERE id <> $1 AND (store_key = $1 OR (slug = $1 AND store_key = ''))),
		        EXISTS (SELECT 1 FROM workspaces WHERE id <> $1 AND id = $2)`,
		workspaceID, key.String()).Scan(&idShared, &keyShared); err != nil {
		return "", fmt.Errorf("find whose rows a name holds: %w", err)
	}
	shared := map[string]bool{key.String(): keyShared, workspaceID: idShared}

	var own, parts []string
	for _, name := range slices.Compact([]string{workspaceID, key.String()}) {
		if !shared[name] {
			own = append(own, name)
			continue
		}
		parts = append(parts, inClause("workspace_id", []string{name}, ph, args)+
			" AND project_id IN (SELECT id FROM projects WHERE workspace_id = "+ph()+")")
		*args = append(*args, workspaceID)
	}
	if len(own) > 0 {
		parts = append(parts, inClause("workspace_id", own, ph, args))
	}
	return "(" + strings.Join(parts, " OR ") + ")", nil
}

// inClause renders "column IN ($n, ...)" for keys and appends them to args.
func inClause(column string, keys []string, ph func() string, args *[]any) string {
	marks := make([]string, len(keys))
	for i, k := range keys {
		marks[i] = ph()
		*args = append(*args, k)
	}
	return column + " IN (" + strings.Join(marks, ", ") + ")"
}

// projectSetClause renders the condition that a row belongs to one of ids. The
// empty id matches the rows filed under no project. An empty set matches no
// row.
func projectSetClause(ids []string, ph func() string, args *[]any) string {
	if len(ids) == 0 {
		return "FALSE"
	}
	return inClause("project_id", ids, ph, args)
}

// ActivityResult is a paginated result set.
type ActivityResult struct {
	Activities []Activity `json:"activities"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// ActivityStore persists activities.
type ActivityStore struct {
	db *sql.DB
}

// NewActivityStore creates a PostgreSQL-backed activity store.
func NewActivityStore(db *sql.DB) *ActivityStore {
	return &ActivityStore{db: db}
}

// activityInsertColumns are the columns Create and AddToRollup write, in the
// order activityInsertArgs returns their values.
const activityInsertColumns = `id, event_id, workspace_id, project_id, stream, actor_id, actor_name,
	type, entity_type, entity_id, summary, data, created_at,
	kind, actor_kind, session, locales, coordinates, counts`

const activityInsertValues = `$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
	$14, $15, $16, $17, $18, $19`

// prepare fills an activity's defaults before it is written.
func (a *Activity) prepare() {
	if a.ID == "" {
		a.ID = id.New()
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	// The column keeps microseconds. Truncating here makes the value the
	// caller holds the value a later read returns.
	a.CreatedAt = a.CreatedAt.UTC().Truncate(time.Microsecond)
	if a.Data == nil {
		a.Data = map[string]string{}
	}
}

func activityInsertArgs(a *Activity) []any {
	marshal := func(v any, empty string) string {
		raw, err := json.Marshal(v)
		if err != nil || string(raw) == "null" {
			return empty
		}
		return string(raw)
	}
	locales := a.Locales
	if locales == nil {
		locales = []string{}
	}
	return []any{
		a.ID, a.EventID, a.WorkspaceID, a.ProjectID, a.Stream, a.ActorID, a.ActorName,
		string(a.Type), a.EntityType, a.EntityID, a.Summary,
		marshal(a.Data, "{}"), a.CreatedAt,
		string(a.Kind), a.ActorKind, a.Session, locales,
		marshal(a.Coordinates, "{}"), marshal(a.Counts, "{}"),
	}
}

// Create inserts a new activity.
func (s *ActivityStore) Create(ctx context.Context, a *Activity) error {
	a.prepare()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO activities (`+activityInsertColumns+`)
		 VALUES (`+activityInsertValues+`)
		 ON CONFLICT DO NOTHING`,
		activityInsertArgs(a)...)
	return err
}

// RollupItem is one thing a roll-up row counts: a decision, by the event that
// announced it, or one text somebody changed.
type RollupItem struct {
	// ID names the item. The row counts an item once, however often it is
	// filed.
	ID string
	// BlockID and Locale name the text the item is about, Locale by its variant
	// and empty for the source text. An item about no single text has neither.
	BlockID, Locale string
}

// AddToRollup files items into the roll-up row a: the row is created when it is
// not there, and otherwise a.Counts is added to its counts. a.Counts is what one
// item counts, and each item not filed before adds it. An item filed again
// counts nothing and moves to a.CreatedAt, so a redelivered event is counted
// once and a text changed twice is one text.
func (s *ActivityStore) AddToRollup(ctx context.Context, a *Activity, items ...RollupItem) error {
	if a.ID == "" || slices.ContainsFunc(items, func(it RollupItem) bool { return it.ID == "" }) {
		return errors.New("a roll-up needs a row id and an id for each item")
	}
	if len(items) == 0 {
		return nil
	}
	a.prepare()
	// The row records no single event: many events share it.
	a.EventID = ""

	ids, blocks, locales := make([]string, len(items)), make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		ids[i], blocks[i], locales[i] = it.ID, it.BlockID, it.Locale
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// xmax is zero for a row this statement inserted, and set for one it
	// updated.
	var added int
	if err := tx.QueryRowContext(ctx,
		`WITH filed AS (
			INSERT INTO activity_rollup_events (event_id, activity_id, block_id, locale, created_at)
			SELECT DISTINCT ON (k.id) k.id, $2, k.block, k.locale, $5
			FROM unnest($1::text[], $3::text[], $4::text[]) AS k(id, block, locale)
			ORDER BY k.id
			ON CONFLICT (event_id) DO UPDATE SET created_at = GREATEST(activity_rollup_events.created_at, EXCLUDED.created_at)
			RETURNING (xmax = 0) AS added
		 ) SELECT COUNT(*) FILTER (WHERE added) FROM filed`,
		ids, a.ID, blocks, locales, a.CreatedAt).Scan(&added); err != nil {
		return fmt.Errorf("file the items of a roll-up: %w", err)
	}
	if added == 0 {
		return tx.Commit()
	}
	row := *a
	row.Counts = make(map[string]int, len(a.Counts))
	for k, n := range a.Counts {
		row.Counts[k] = n * added
	}
	// Each count is added key by key; a key only one side holds keeps its
	// value.
	_, err = tx.ExecContext(ctx,
		`INSERT INTO activities (`+activityInsertColumns+`)
		 VALUES (`+activityInsertValues+`)
		 ON CONFLICT (id) DO UPDATE SET counts = (
			SELECT COALESCE(jsonb_object_agg(k,
				COALESCE((activities.counts->>k)::bigint, 0) + COALESCE((EXCLUDED.counts->>k)::bigint, 0)), '{}'::jsonb)
			FROM jsonb_object_keys(activities.counts || EXCLUDED.counts) AS k
		 )`,
		activityInsertArgs(&row)...)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// RollupText is a text a roll-up row counts: when it was last filed, by the
// variant of its translation, empty for the source text.
type RollupText struct {
	BlockID, Locale string
	At              time.Time
}

// rollupTextItems is how many of a row's newest items RollupTexts looks for its
// texts in. A text can be filed several times, for a change and for the decision
// on it.
const rollupTextItems = 40

// RollupTexts returns the texts filed last into each of the roll-up rows, newest
// first and at most per of a row, in one read.
func (s *ActivityStore) RollupTexts(ctx context.Context, activityIDs []string, per int) (map[string][]RollupText, error) {
	out := make(map[string][]RollupText, len(activityIDs))
	if len(activityIDs) == 0 || per <= 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT k.id, x.block_id, x.locale, x.at
		 FROM unnest($1::text[]) AS k(id)
		 CROSS JOIN LATERAL (
			SELECT n.block_id, n.locale, MAX(n.created_at) AS at FROM (
				SELECT r.block_id, r.locale, r.created_at FROM activity_rollup_events r
				WHERE r.activity_id = k.id ORDER BY r.created_at DESC LIMIT $3
			) n WHERE n.block_id <> ''
			GROUP BY n.block_id, n.locale ORDER BY at DESC, n.block_id LIMIT $2
		 ) x`, activityIDs, per, max(per, rollupTextItems))
	if err != nil {
		return nil, fmt.Errorf("read the texts of a roll-up: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t RollupText
		if err := rows.Scan(&id, &t.BlockID, &t.Locale, &t.At); err != nil {
			return nil, fmt.Errorf("scan a text of a roll-up: %w", err)
		}
		out[id] = append(out[id], t)
	}
	return out, rows.Err()
}

// RollupTextCounts returns how many different texts each of the roll-up rows is
// about, by id. A text somebody changes and then approves is filed twice and is
// one text. An item about no single text, such as a bulk approval, adds what it
// counts.
func (s *ActivityStore) RollupTextCounts(ctx context.Context, activityIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(activityIDs))
	if len(activityIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.id, counted.n - named.items + named.texts
		 FROM activities a
		 CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(value::bigint), 0) AS n FROM jsonb_each_text(a.counts)
		 ) counted
		 CROSS JOIN LATERAL (
			SELECT COUNT(*) AS items, COUNT(DISTINCT (r.block_id, r.locale)) AS texts
			FROM activity_rollup_events r WHERE r.activity_id = a.id AND r.block_id <> ''
		 ) named
		 WHERE a.id = ANY($1::text[])`, activityIDs)
	if err != nil {
		return nil, fmt.Errorf("count the texts of a roll-up: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("scan the texts of a roll-up: %w", err)
		}
		out[id] = n
	}
	return out, rows.Err()
}

// EditedText is one text a change set changed, by the variant of its
// translation, empty for the source text.
type EditedText struct{ BlockID, Locale string }

// editedTypes are the change types of the change log that say a person or a
// tool wrote other words.
var editedTypes = []string{"source_modified", HistoryTargetAdded, HistoryTargetModified, HistoryTargetRemoved}

// EditedTexts returns the texts of the project that the writes recorded under
// one correlation id changed. A decision on a text changes none.
func (s *ActivityStore) EditedTexts(ctx context.Context, projectID, correlationID string) ([]EditedText, error) {
	if projectID == "" || correlationID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT block_id, COALESCE(locale, '') FROM change_log
		 WHERE project_id = $1 AND correlation_id = $2 AND change_type = ANY($3)
		 ORDER BY 1, 2`, projectID, correlationID, editedTypes)
	if err != nil {
		return nil, fmt.Errorf("read the texts of a change: %w", err)
	}
	defer rows.Close()
	var out []EditedText
	for rows.Next() {
		var t EditedText
		if err := rows.Scan(&t.BlockID, &t.Locale); err != nil {
			return nil, fmt.Errorf("scan a text of a change: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Get returns the activity with the id, or nil when there is none.
func (s *ActivityStore) Get(ctx context.Context, id string) (*Activity, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, event_id, workspace_id, project_id, stream, actor_id, actor_name,
		 type, entity_type, entity_id, summary, data, created_at,
		 kind, actor_kind, session, array_to_json(locales)::text, coordinates::text, counts::text
		 FROM activities WHERE id = $1`, id)
	a, err := scanActivity(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// newsClause is the condition ActivityQuery.News adds.
const newsClause = `NOT (
	(kind IN ('` + string(FeedKindConvergenceActivity) + `', '` + string(FeedKindConvergenceRun) + `')
		AND COALESCE((counts->>'produced')::bigint, 0) = 0
		AND (COALESCE(data->>'state', 'converged') = 'converged'
			OR (data->>'state' = 'parked' AND COALESCE(data->>'stall_reason', '') IN ('', 'no_progress', 'checks_failing'))))
	OR (kind = '` + string(FeedKindPush) + `' AND (counts->>'blocks')::bigint IS NOT DISTINCT FROM 0
		AND COALESCE((counts->>'files_removed')::bigint, 0) + COALESCE((counts->>'files_returned')::bigint, 0) + COALESCE((counts->>'source_proposed')::bigint, 0) = 0)
	OR type IN ('` + string(ActivityChangeSetOpened) + `', '` + string(ActivityChangeSetSuperseded) + `'))`

// List returns activities matching the query, newest first.
func (s *ActivityStore) List(ctx context.Context, q ActivityQuery) (*ActivityResult, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	whereClause, args, ph, err := s.where(ctx, q)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(
		`SELECT id, event_id, workspace_id, project_id, stream, actor_id, actor_name,
		 type, entity_type, entity_id, summary, data, created_at,
		 kind, actor_kind, session, array_to_json(locales)::text, coordinates::text, counts::text
		 FROM activities %s ORDER BY created_at DESC, id DESC LIMIT %s`, whereClause, ph())
	args = append(args, q.Limit+1)
	return s.list(ctx, q, query, args)
}

// ActivityDay counts the rows of one kind filed on one UTC day.
type ActivityDay struct {
	Day   string
	Kind  FeedKind
	Count int
}

// CountByDay counts the rows the query lists per UTC day and kind, in one
// grouped read on the same filters List applies. Limit and Cursor are
// ignored.
func (s *ActivityStore) CountByDay(ctx context.Context, q ActivityQuery) ([]ActivityDay, error) {
	q.Cursor = ""
	whereClause, args, _, err := s.where(ctx, q)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(`SELECT to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD'), kind, COUNT(*)
		 FROM activities %s GROUP BY 1, 2`, whereClause)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("count activities by day: %w", err)
	}
	defer rows.Close()
	var out []ActivityDay
	for rows.Next() {
		var d ActivityDay
		if err := rows.Scan(&d.Day, &d.Kind, &d.Count); err != nil {
			return nil, fmt.Errorf("scan activity day: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// where builds the WHERE clause of a query's filters, with its arguments and
// the placeholder counter, for List to add its limit.
func (s *ActivityStore) where(ctx context.Context, q ActivityQuery) (string, []any, func() string, error) {
	var where []string
	var args []any
	n := 0
	ph := func() string { n++; return fmt.Sprintf("$%d", n) }

	if q.WorkspaceID != "" {
		of, err := s.ofWorkspace(ctx, q.WorkspaceID, ph, &args)
		if err != nil {
			return "", nil, nil, err
		}
		where = append(where, of)
	}
	if q.ProjectID != "" {
		where = append(where, "project_id = "+ph())
		args = append(args, q.ProjectID)
	}
	if q.ProjectIDs != nil {
		where = append(where, projectSetClause(q.ProjectIDs, ph, &args))
	}
	if q.Stream != "" {
		where = append(where, "stream = "+ph())
		args = append(args, q.Stream)
	}
	if q.ActorID != "" {
		where = append(where, "actor_id = "+ph())
		args = append(args, q.ActorID)
	}
	// A single prefix cannot express a set that spans families ("review.*" plus
	// "task.*"), so Types ORs one LIKE per prefix.
	if len(q.Types) > 0 {
		likes := make([]string, 0, len(q.Types))
		for _, t := range q.Types {
			if t == "" {
				continue
			}
			likes = append(likes, "type LIKE "+ph())
			args = append(args, t+"%")
		}
		if len(likes) > 0 {
			where = append(where, "("+strings.Join(likes, " OR ")+")")
		}
	} else if q.Type != "" {
		where = append(where, "type LIKE "+ph())
		args = append(args, q.Type+"%")
	}
	if !q.Since.IsZero() {
		where = append(where, "created_at > "+ph())
		args = append(args, q.Since.UTC())
	}
	if !q.Until.IsZero() {
		where = append(where, "created_at < "+ph())
		args = append(args, q.Until.UTC())
	}
	if q.FeedOnly || len(q.Kinds) > 0 {
		where = append(where, "kind <> ''")
	}
	if len(q.Kinds) > 0 {
		kinds := make([]string, len(q.Kinds))
		for i, k := range q.Kinds {
			kinds[i] = string(k)
		}
		where = append(where, inClause("kind", kinds, ph, &args))
	}
	if q.News {
		where = append(where, newsClause)
	}
	if q.Locale != "" {
		where = append(where, ph()+" = ANY(locales)")
		args = append(args, q.Locale)
	}
	if len(q.Coordinates) > 0 {
		raw, err := json.Marshal(q.Coordinates)
		if err != nil {
			return "", nil, nil, err
		}
		where = append(where, "coordinates @> "+ph()+"::jsonb")
		args = append(args, string(raw))
	}
	if q.ActorKind != "" {
		where = append(where, "actor_kind = "+ph())
		args = append(args, q.ActorKind)
	}
	if q.Cursor != "" {
		at, rowID, err := decodeActivityCursor(q.Cursor)
		if err != nil {
			return "", nil, nil, err
		}
		where = append(where, fmt.Sprintf("(created_at, id) < (%s, %s)", ph(), ph()))
		args = append(args, at, rowID)
	}

	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}
	return whereClause, args, ph, nil
}

func (s *ActivityStore) list(ctx context.Context, q ActivityQuery, query string, args []any) (*ActivityResult, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var activities []Activity
	for rows.Next() {
		a, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		if q.WorkspaceID != "" {
			a.WorkspaceID = q.WorkspaceID
		}
		// The address the workspace had when the event was written opens
		// nothing any more once it has changed.
		delete(a.Data, "workspace_slug")
		activities = append(activities, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := &ActivityResult{}
	if len(activities) > q.Limit {
		result.Activities = activities[:q.Limit]
		result.NextCursor = encodeActivityCursor(activities[q.Limit-1])
	} else {
		result.Activities = activities
	}

	return result, nil
}

func scanActivity(row scanner) (*Activity, error) {
	var a Activity
	var typ, dataJSON, kind, localesJSON, coordsJSON, countsJSON string

	err := row.Scan(
		&a.ID, &a.EventID, &a.WorkspaceID, &a.ProjectID, &a.Stream,
		&a.ActorID, &a.ActorName, &typ, &a.EntityType,
		&a.EntityID, &a.Summary, &dataJSON, &a.CreatedAt,
		&kind, &a.ActorKind, &a.Session, &localesJSON, &coordsJSON, &countsJSON,
	)
	if err != nil {
		return nil, err
	}

	a.Type = ActivityType(typ)
	a.Kind = FeedKind(kind)
	for _, f := range []struct {
		raw string
		dst any
	}{{localesJSON, &a.Locales}, {coordsJSON, &a.Coordinates}, {countsJSON, &a.Counts}} {
		if f.raw == "" {
			continue
		}
		if err := json.Unmarshal([]byte(f.raw), f.dst); err != nil {
			return nil, fmt.Errorf("activity %s: unmarshal feed fields: %w", a.ID, err)
		}
	}
	if len(a.Locales) == 0 {
		a.Locales = nil
	}
	if len(a.Coordinates) == 0 {
		a.Coordinates = nil
	}
	if len(a.Counts) == 0 {
		a.Counts = nil
	}
	if dataJSON != "" {
		if err := json.Unmarshal([]byte(dataJSON), &a.Data); err != nil {
			return nil, fmt.Errorf("activity %s: unmarshal data: %w", a.ID, err)
		}
	}
	if a.Data == nil {
		a.Data = map[string]string{}
	}

	return &a, nil
}

// GetActivitySeenAt returns when the user last viewed the activity feed.
// Returns zero time if never viewed.
func (s *ActivityStore) GetActivitySeenAt(ctx context.Context, userID, workspaceID string) (time.Time, error) {
	var t time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM activity_state WHERE user_id = $1 AND workspace_id = $2`,
		userID, workspaceID).Scan(&t)
	if err != nil {
		return time.Time{}, nil // never seen
	}
	return t.UTC(), nil
}

// SetActivitySeenAt records when the user last viewed the activity feed.
func (s *ActivityStore) SetActivitySeenAt(ctx context.Context, userID, workspaceID string, seenAt time.Time) error {
	tsVal := seenAt.UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO activity_state (user_id, workspace_id, last_seen_at)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (user_id, workspace_id) DO UPDATE SET last_seen_at = $3`,
		userID, workspaceID, tsVal)
	return err
}

// CountNewActivities returns the number of activities newer than the user's
// last seen timestamp, in the workspace with the id. projectIDs, when non-nil,
// counts only rows of these projects, with the meaning ActivityQuery.ProjectIDs
// gives it.
func (s *ActivityStore) CountNewActivities(ctx context.Context, userID, workspaceID string, projectIDs []string) (int, error) {
	seenAt, _ := s.GetActivitySeenAt(ctx, userID, workspaceID)
	if seenAt.IsZero() {
		return 0, nil // never viewed = no indicator (avoid showing dot on first visit)
	}
	n := 0
	ph := func() string { n++; return fmt.Sprintf("$%d", n) }
	var args []any
	where, err := s.ofWorkspace(ctx, workspaceID, ph, &args)
	if err != nil {
		return 0, err
	}
	if projectIDs != nil {
		where += " AND " + projectSetClause(projectIDs, ph, &args)
	}
	query := fmt.Sprintf(`SELECT COUNT(*) FROM activities WHERE %s AND created_at > %s`, where, ph())
	args = append(args, seenAt.UTC())

	var count int
	err = s.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}
