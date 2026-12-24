package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/pseudo"
	"github.com/neokapi/neokapi/host/venue/bundle"
)

// DeliveryBarDefault is who set a bar no member has set: the bar a language
// has before anyone sets one.
const DeliveryBarDefault = "default"

// DeliveryBar is the delivery bar of one language of a project, as a member
// set it: which origins, review states and check outcomes a publication
// admits.
type DeliveryBar struct {
	ProjectID string
	Locale    string
	Bar       bundle.Bar
	// SetBy is the member who set the bar, or DeliveryBarDefault. It is
	// never published: the bundle carries only the bar.
	SetBy  string
	Reason string
	SetAt  time.Time
}

// DefaultDeliveryBar is the bar a language has before a member sets one. A
// pseudo-locale exists to exercise the pipeline, so its default admits every
// origin and review state with no failing check. Any other language admits
// translations at translated or above with no failing check: what a project
// with no gates of its own already treats as shippable.
func DefaultDeliveryBar(locale string) bundle.Bar {
	if locale == string(pseudo.Above) || locale == string(pseudo.Below) {
		return bundle.Bar{NoFailingChecks: true, Default: true}
	}
	return bundle.Bar{MinReview: "translated", NoFailingChecks: true, Default: true}
}

// DeliveryBarStore keeps each project's delivery bars. A bar is never
// overwritten: setting one adds a row, so the rows of a language are its
// history and the newest is the bar in force.
type DeliveryBarStore struct {
	db  *sql.DB
	now func() time.Time
}

// NewDeliveryBarStore returns the store over the server's database.
func NewDeliveryBarStore(db *sql.DB) *DeliveryBarStore {
	return &DeliveryBarStore{db: db, now: time.Now}
}

// Set records bar as the delivery bar of locale in project, set by setBy for
// reason.
func (s *DeliveryBarStore) Set(ctx context.Context, projectID, locale string, bar bundle.Bar, setBy, reason string) error {
	if projectID == "" || locale == "" {
		return refusal.New("a delivery bar needs a project and a language")
	}
	if bar.MinReview != "" && !bundle.ValidReview(bar.MinReview) {
		return refusal.Newf("min_review %q is not a review state (new, draft, translated or established)", bar.MinReview)
	}
	origins := slices.Clone(bar.Origins)
	for _, o := range origins {
		switch o {
		case bundle.OriginAI, bundle.OriginMemory, bundle.OriginHuman, bundle.OriginUnknown:
		default:
			return refusal.Newf("origin %q is not one of ai, memory, human or unknown", o)
		}
	}
	slices.Sort(origins)
	origins = slices.Compact(origins)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO delivery_bars (project_id, locale, origins, min_review, no_failing_checks, set_by, reason, set_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		projectID, locale, strings.Join(origins, ","), bar.MinReview, bar.NoFailingChecks, setBy, reason, deliveryTime(s.now()))
	if err != nil {
		return fmt.Errorf("record the delivery bar of %s in %s: %w", locale, projectID, err)
	}
	return nil
}

// Current returns the bar in force for each of locales in project: the newest
// one a member set, or the language's default.
func (s *DeliveryBarStore) Current(ctx context.Context, projectID string, locales []string) (map[string]DeliveryBar, error) {
	out := make(map[string]DeliveryBar, len(locales))
	for _, l := range locales {
		out[l] = DeliveryBar{ProjectID: projectID, Locale: l, Bar: DefaultDeliveryBar(l), SetBy: DeliveryBarDefault}
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT locale, origins, min_review, no_failing_checks, set_by, reason, set_at
		 FROM delivery_bars WHERE project_id = $1 ORDER BY locale, set_at`, projectID)
	if err != nil {
		return nil, fmt.Errorf("read the delivery bars of %s: %w", projectID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var b DeliveryBar
		var origins, setAt string
		if err := rows.Scan(&b.Locale, &origins, &b.Bar.MinReview, &b.Bar.NoFailingChecks, &b.SetBy, &b.Reason, &setAt); err != nil {
			return nil, fmt.Errorf("read the delivery bars of %s: %w", projectID, err)
		}
		if _, asked := out[b.Locale]; !asked && len(locales) > 0 {
			continue
		}
		if origins != "" {
			b.Bar.Origins = strings.Split(origins, ",")
		}
		b.ProjectID = projectID
		if b.SetAt, err = time.Parse(deliveryTimeLayout, setAt); err != nil {
			return nil, fmt.Errorf("delivery bar of %s in %s: parse set_at: %w", b.Locale, projectID, err)
		}
		out[b.Locale] = b // rows climb in set_at, so the newest wins
	}
	return out, rows.Err()
}

// DeliveryOptIn is whether a project publishes its translations to the
// public delivery bucket, as a member last set it. A project with no row has
// never opted in and publishes nothing.
type DeliveryOptIn struct {
	ProjectID string
	Enabled   bool
	SetBy     string
	Reason    string
	SetAt     time.Time
}

// SetOptIn records whether project publishes its translations, set by setBy
// for reason. Like a bar, it adds a row, so the rows are the project's history
// and the newest is in force.
func (s *DeliveryBarStore) SetOptIn(ctx context.Context, projectID string, enabled bool, setBy, reason string) error {
	if projectID == "" {
		return refusal.New("a delivery opt-in needs a project")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO delivery_opt_ins (project_id, enabled, set_by, reason, set_at)
		 VALUES ($1, $2, $3, $4, $5)`,
		projectID, enabled, setBy, reason, deliveryTime(s.now()))
	if err != nil {
		return fmt.Errorf("record the delivery opt-in of %s: %w", projectID, err)
	}
	return nil
}

// OptIn returns the opt-in in force for project: the newest one a member set,
// or a disabled one when nobody has set it.
func (s *DeliveryBarStore) OptIn(ctx context.Context, projectID string) (DeliveryOptIn, error) {
	out := DeliveryOptIn{ProjectID: projectID}
	var setAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT enabled, set_by, reason, set_at FROM delivery_opt_ins
		 WHERE project_id = $1 ORDER BY set_at DESC LIMIT 1`, projectID).
		Scan(&out.Enabled, &out.SetBy, &out.Reason, &setAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("read the delivery opt-in of %s: %w", projectID, err)
	}
	if out.SetAt, err = time.Parse(deliveryTimeLayout, setAt); err != nil {
		return out, fmt.Errorf("delivery opt-in of %s: parse set_at: %w", projectID, err)
	}
	return out, nil
}
