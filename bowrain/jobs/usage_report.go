package jobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/storekey"
)

// UsageQuery selects the AI usage a report covers: a time range, optionally
// one workspace, bucketed by day or hour and split by one dimension.
type UsageQuery struct {
	From, To time.Time
	// Workspace narrows to the workspace with this address (slug); empty
	// covers every workspace.
	Workspace string
	// Bucket is "day" or "hour".
	Bucket string
	// Split is "operation", "model" or "project".
	Split string
	// TopJobs is how many of the jobs that used the most tokens to return.
	TopJobs int
	// Now anchors the month the quota rows measure.
	Now time.Time
}

// UsageQueryError is a query UsageReport refuses before it reads anything.
type UsageQueryError struct{ msg string }

func (e *UsageQueryError) Error() string { return e.msg }

func invalidQuery(format string, args ...any) error {
	return &UsageQueryError{msg: fmt.Sprintf(format, args...)}
}

// maxSeriesRows bounds the series one report returns: buckets times the
// distinct values of the split. A report that would pass it is refused
// rather than cut short, because the totals are summed from the series.
const maxSeriesRows = 10000

// MaxUsageRange is the longest range one report reads.
const MaxUsageRange = 31 * 24 * time.Hour

// maxQuotaRows bounds the workspaces the month-to-date rows list.
const maxQuotaRows = 100

// UsageReport is the AI usage of a range: a series per bucket and split key,
// the totals, the jobs that used the most tokens and each workspace's month
// to date against its quota.
type UsageReport struct {
	From   time.Time        `json:"from"`
	To     time.Time        `json:"to"`
	Bucket string           `json:"bucket"`
	Split  string           `json:"split"`
	Series []UsagePoint     `json:"series"`
	Totals UsageTotals      `json:"totals"`
	Jobs   []JobUsage       `json:"top_jobs"`
	Quotas []WorkspaceQuota `json:"quotas"`
}

// UsageTotals sums calls and tokens.
type UsageTotals struct {
	Calls        int64 `json:"calls"`
	PromptTokens int64 `json:"prompt_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// UsagePoint is one bucket's usage for one split key.
type UsagePoint struct {
	At  time.Time `json:"at"`
	Key string    `json:"key"`
	UsageTotals
}

// JobUsage is one job's usage within the range.
type JobUsage struct {
	JobID     string    `json:"job_id"`
	Operation string    `json:"operation"`
	ProjectID string    `json:"project_id"`
	Workspace string    `json:"workspace"`
	FirstCall time.Time `json:"first_call"`
	LastCall  time.Time `json:"last_call"`
	UsageTotals
}

// WorkspaceQuota is a workspace's tokens this month that count for its monthly
// limit (ai_quotas, DefaultMonthlyQuota when it has no row).
type WorkspaceQuota struct {
	Workspace    string `json:"workspace"`
	UsedTokens   int64  `json:"used_tokens"`
	MonthlyLimit int64  `json:"monthly_limit"`
}

// splitColumns maps a split to the column it groups by. The column is
// written into the query, so only these names reach it.
var splitColumns = map[string]string{"operation": "operation", "model": "model", "project": "project_id"}

// UsageReport reads the AI usage q selects. Every read is bounded by the
// range (indexed by created_at, or by workspace and created_at), and the jobs
// and quota rows by a limit.
func (s *QuotaStoreDB) UsageReport(ctx context.Context, q UsageQuery) (*UsageReport, error) {
	col, ok := splitColumns[q.Split]
	if !ok {
		return nil, invalidQuery("split %q is not operation, model or project", q.Split)
	}
	if q.Bucket != "day" && q.Bucket != "hour" {
		return nil, invalidQuery("bucket %q is not day or hour", q.Bucket)
	}
	if !q.To.After(q.From) {
		return nil, invalidQuery("the range ends before it starts")
	}
	if q.To.Sub(q.From) > MaxUsageRange {
		return nil, invalidQuery("a report covers at most %d days", int(MaxUsageRange.Hours()/24))
	}
	if q.TopJobs <= 0 {
		q.TopJobs = 20
	}
	out := &UsageReport{From: q.From, To: q.To, Bucket: q.Bucket, Split: q.Split,
		Series: []UsagePoint{}, Jobs: []JobUsage{}, Quotas: []WorkspaceQuota{}}
	stored, err := s.storedNameAt(ctx, q.Workspace)
	if err != nil {
		return nil, err
	}

	// $3 is the workspace's key or ''; the planner keeps the index on created_at
	// or on (workspace_slug, created_at), and the range bounds both.
	where := `created_at >= $1 AND created_at < $2 AND ($3 = '' OR workspace_slug = $3)`
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT date_trunc('%s', created_at AT TIME ZONE 'UTC') AS at, %s,
			COUNT(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(output_tokens), 0), COALESCE(SUM(total_tokens), 0)
		FROM ai_usage WHERE %s
		GROUP BY 1, 2 ORDER BY 1, 2 LIMIT %d`, q.Bucket, col, where, maxSeriesRows+1),
		q.From, q.To, stored)
	if err != nil {
		return nil, fmt.Errorf("usage series: %w", err)
	}
	for rows.Next() {
		var p UsagePoint
		if err := rows.Scan(&p.At, &p.Key, &p.Calls, &p.PromptTokens, &p.OutputTokens, &p.TotalTokens); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("usage series: %w", err)
		}
		if len(out.Series) == maxSeriesRows {
			_ = rows.Close()
			return nil, invalidQuery("more than %d points; pick a shorter range, days, or one workspace", maxSeriesRows)
		}
		p.At = p.At.UTC()
		out.Series = append(out.Series, p)
		out.Totals.Calls += p.Calls
		out.Totals.PromptTokens += p.PromptTokens
		out.Totals.OutputTokens += p.OutputTokens
		out.Totals.TotalTokens += p.TotalTokens
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("usage series: %w", err)
	}

	rows, err = s.db.QueryContext(ctx, `
		SELECT job_id, operation, project_id, workspace_slug, MIN(created_at), MAX(created_at),
			COUNT(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(output_tokens), 0), COALESCE(SUM(total_tokens), 0)
		FROM ai_usage WHERE `+where+`
		GROUP BY job_id, operation, project_id, workspace_slug
		ORDER BY SUM(total_tokens) DESC, job_id LIMIT $4`,
		q.From, q.To, stored, q.TopJobs)
	if err != nil {
		return nil, fmt.Errorf("usage by job: %w", err)
	}
	for rows.Next() {
		var j JobUsage
		if err := rows.Scan(&j.JobID, &j.Operation, &j.ProjectID, &j.Workspace, &j.FirstCall, &j.LastCall,
			&j.Calls, &j.PromptTokens, &j.OutputTokens, &j.TotalTokens); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("usage by job: %w", err)
		}
		j.FirstCall, j.LastCall = j.FirstCall.UTC(), j.LastCall.UTC()
		out.Jobs = append(out.Jobs, j)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("usage by job: %w", err)
	}

	monthStart := time.Date(q.Now.Year(), q.Now.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err = s.db.QueryContext(ctx, `
		SELECT u.workspace_slug, u.used, COALESCE(q.monthly_limit, $3), q.monthly_limit IS NULL, u.paid
		FROM (SELECT workspace_slug, SUM(total_tokens) AS used,
		             COALESCE(SUM(total_tokens) FILTER (WHERE spends_credits), 0) AS paid
		      FROM ai_usage
		      WHERE created_at >= $1 AND ($2 = '' OR workspace_slug = $2)
		      GROUP BY workspace_slug) u
		LEFT JOIN ai_quotas q ON q.workspace_slug = u.workspace_slug
		ORDER BY u.used DESC, u.workspace_slug LIMIT $4`,
		monthStart, stored, DefaultMonthlyQuota, maxQuotaRows)
	if err != nil {
		return nil, fmt.Errorf("usage against quota: %w", err)
	}
	defer rows.Close()
	paid := make(map[string]int64) // the tokens that credits pay for, by stored name, under the default limit
	for rows.Next() {
		var w WorkspaceQuota
		var byDefault bool
		var paidTokens int64
		if err := rows.Scan(&w.Workspace, &w.UsedTokens, &w.MonthlyLimit, &byDefault, &paidTokens); err != nil {
			return nil, fmt.Errorf("usage against quota: %w", err)
		}
		if byDefault && paidTokens > 0 {
			paid[w.Workspace] = paidTokens
		}
		out.Quotas = append(out.Quotas, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage against quota: %w", err)
	}
	if err := s.takeOutPaidCalls(ctx, out.Quotas, paid); err != nil {
		return nil, fmt.Errorf("usage against quota: %w", err)
	}
	return out, s.nameWorkspaces(ctx, out)
}

// takeOutPaidCalls subtracts the tokens in paid from the rows whose ceiling leaves
// them out (ceilingOf), and sorts the rows again.
func (s *QuotaStoreDB) takeOutPaidCalls(ctx context.Context, quotas []WorkspaceQuota, paid map[string]int64) error {
	if s.credits == nil || len(paid) == 0 {
		return nil
	}
	owners, err := storekey.Owners(ctx, s.db, slices.Collect(maps.Keys(paid)))
	if err != nil {
		return err
	}
	for i, q := range quotas {
		owner, ok := owners[q.Workspace]
		if !ok || paid[q.Workspace] == 0 {
			continue
		}
		limited, err := s.credits.LimitedByCredits(ctx, owner.ID)
		if err != nil {
			return err
		}
		if limited {
			quotas[i].UsedTokens -= paid[q.Workspace]
		}
	}
	slices.SortStableFunc(quotas, func(a, b WorkspaceQuota) int { return cmp.Compare(b.UsedTokens, a.UsedTokens) })
	return nil
}

// storedNameAt is the name that usage rows hold for the workspace at an
// address. An address no workspace has is returned as it is: a workspace since
// deleted may have left rows under it.
func (s *QuotaStoreDB) storedNameAt(ctx context.Context, slug string) (string, error) {
	if slug == "" {
		return "", nil
	}
	var workspaceID string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE slug = $1`, slug).Scan(&workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return slug, nil
	}
	if err != nil {
		return "", fmt.Errorf("usage of one workspace: %w", err)
	}
	return s.key(ctx, workspaceID)
}

// nameWorkspaces puts the address each workspace has at present in the place of
// the name its rows are stored under.
func (s *QuotaStoreDB) nameWorkspaces(ctx context.Context, r *UsageReport) error {
	stored := make([]string, 0, len(r.Jobs)+len(r.Quotas))
	for _, j := range r.Jobs {
		stored = append(stored, j.Workspace)
	}
	for _, q := range r.Quotas {
		stored = append(stored, q.Workspace)
	}
	owners, err := storekey.Owners(ctx, s.db, stored)
	if err != nil {
		return err
	}
	for i := range r.Jobs {
		if o, ok := owners[r.Jobs[i].Workspace]; ok {
			r.Jobs[i].Workspace = o.Slug
		}
	}
	for i := range r.Quotas {
		if o, ok := owners[r.Quotas[i].Workspace]; ok {
			r.Quotas[i].Workspace = o.Slug
		}
	}
	return nil
}
