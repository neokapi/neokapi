package billing

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// sentEmails records the emails of a BillingNotifier, and fails while err is set.
type sentEmails struct {
	mu   sync.Mutex
	sent []string
	err  error
	// next has the date of the next credits in the last email, by workspace.
	next map[string]time.Time
}

func (m *sentEmails) add(line string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, line)
	return nil
}

func (m *sentEmails) SendCreditsLow(_ context.Context, ws string, _, _ int64, next time.Time) error {
	if m.next == nil {
		m.next = map[string]time.Time{}
	}
	m.next[ws] = next
	return m.add("low " + ws)
}

func (m *sentEmails) SendCreditsUsedUp(_ context.Context, ws string) error {
	return m.add("used up " + ws)
}

func (m *sentEmails) SendPaymentDue(_ context.Context, ws, email string) error {
	return m.add("payment " + ws + " " + email)
}

func (m *sentEmails) SendPaymentConfirm(_ context.Context, ws, email string) error {
	return m.add("confirm " + ws + " " + email)
}

func (m *sentEmails) SendPurchase(_ context.Context, p Purchase) error {
	if p.WithdrawnAt != nil {
		return m.add("withdrawn " + p.WorkspaceID + " " + string(p.Kind))
	}
	return m.add("bought " + p.WorkspaceID + " " + string(p.Kind))
}

func (m *sentEmails) SendRunning(_ context.Context, r RunningSubscription) error {
	return m.add("running " + r.WorkspaceID + " " + r.Due)
}

// noticesInMemory is a NoticeStore for the tests of the callers.
type noticesInMemory struct {
	mu     sync.Mutex
	claims []string
}

func (s *noticesInMemory) ClaimNotice(_ context.Context, ws string, notice Notice, occasion string, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ws + " " + string(notice) + " " + occasion
	if slices.Contains(s.claims, key) {
		return false, nil
	}
	s.claims = append(s.claims, key)
	return true, nil
}

func (s *noticesInMemory) ReleaseNotice(_ context.Context, ws string, notice Notice, occasion string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ws + " " + string(notice) + " " + occasion
	s.claims = slices.DeleteFunc(s.claims, func(k string) bool { return k == key })
	return nil
}

func notifierOf(mails *sentEmails) *BillingNotifier {
	return &BillingNotifier{Store: &noticesInMemory{}, Mailer: mails}
}

func TestBillingNotifier_OnceForAnOccasion(t *testing.T) {
	db := pgtest.NewTestDB(t)
	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	mails := &sentEmails{}
	n := &BillingNotifier{Store: store, Mailer: mails}
	ctx := t.Context()
	month := &CreditAllocation{Source: SourcePlan, CreditsTotal: 1000, CreditsUsed: 850}
	next := MonthEnd(time.Now())

	var requests sync.WaitGroup
	for range 8 {
		requests.Go(func() { n.NotifyCreditsLow(ctx, "a", month, next) })
	}
	requests.Wait()
	assert.Equal(t, []string{"low a"}, mails.sent)

	n.NotifyCreditsLow(ctx, "b", month, next)
	n.NotifyCreditsUsedUp(ctx, "a", nil)
	n.NotifyCreditsUsedUp(ctx, "a", month)
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_1")
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_1")
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_2")
	assert.Equal(t, []string{
		"low a", "low b", "used up a", "payment a buyer@example.com", "payment a buyer@example.com",
	}, mails.sent)

	// The next month is another occasion.
	_, err = db.ExecContext(ctx, `UPDATE billing_notices SET occasion = '2020-01' WHERE notice = $1`, string(NoticeCreditsLow))
	require.NoError(t, err)
	n.NotifyCreditsLow(ctx, "a", month, next)
	assert.Len(t, mails.sent, 6)

	// So is each paid period, also two in one month.
	for _, day := range []int{3, 3, 28} {
		paid := &CreditAllocation{Source: SourcePayment, PeriodStart: time.Date(2027, 1, day, 9, 0, 0, 0, time.UTC)}
		n.NotifyCreditsLow(ctx, "a", paid, next)
	}
	assert.Len(t, mails.sent, 8)
}

func TestBillingNotifier_SendsAfterAFailure(t *testing.T) {
	db := pgtest.NewTestDB(t)
	store, err := NewPgBillingStore(db)
	require.NoError(t, err)
	mails := &sentEmails{err: errors.New("the mail server is away")}
	n := &BillingNotifier{Store: store, Mailer: mails}

	// The person closes the page while the email is sent.
	ctx, cancel := context.WithCancel(t.Context())
	n.Mailer = canceling{mails, cancel}
	n.NotifyCreditsUsedUp(ctx, "a", nil)
	require.Empty(t, mails.sent)

	mails.err = nil
	n.Mailer = mails
	n.NotifyCreditsUsedUp(t.Context(), "a", nil)
	n.NotifyCreditsUsedUp(t.Context(), "a", nil)
	assert.Equal(t, []string{"used up a"}, mails.sent)
}

// canceling ends the request before the email fails.
type canceling struct {
	BillingMailer
	cancel func()
}

func (m canceling) SendCreditsUsedUp(ctx context.Context, ws string) error {
	m.cancel()
	return m.BillingMailer.SendCreditsUsedUp(ctx, ws)
}

func TestBillingNotifier_WithoutEmails(t *testing.T) {
	for name, n := range map[string]*BillingNotifier{"no notifier": nil, "no mailer": {Store: &noticesInMemory{}}} {
		t.Run(name, func(t *testing.T) {
			require.NotPanics(t, func() {
				n.NotifyCreditsLow(t.Context(), "a", nil, time.Time{})
				n.NotifyCreditsUsedUp(t.Context(), "a", nil)
				n.NotifyPaymentDue(t.Context(), "buyer@example.com", "a", "in_1")
				n.NotifyPaymentConfirm(t.Context(), "buyer@example.com", "a", "in_1")
			})
		})
	}
}
