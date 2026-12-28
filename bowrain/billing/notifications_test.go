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

func (m *sentEmails) SendCreditsLow(_ context.Context, ws string, _, _ int64, resetAt time.Time) error {
	if !resetAt.Equal(MonthEnd(time.Now().UTC())) {
		return errors.New("the credits start again with the next month")
	}
	return m.add("low " + ws)
}

func (m *sentEmails) SendCreditsUsedUp(_ context.Context, ws string) error {
	return m.add("used up " + ws)
}

func (m *sentEmails) SendPaymentDue(_ context.Context, ws, email string) error {
	return m.add("payment " + ws + " " + email)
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

	var requests sync.WaitGroup
	for range 8 {
		requests.Go(func() { n.NotifyCreditsLow(ctx, "a", 850, 1000) })
	}
	requests.Wait()
	assert.Equal(t, []string{"low a"}, mails.sent)

	n.NotifyCreditsLow(ctx, "b", 850, 1000)
	n.NotifyCreditsUsedUp(ctx, "a")
	n.NotifyCreditsUsedUp(ctx, "a")
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_1")
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_1")
	n.NotifyPaymentDue(ctx, "buyer@example.com", "a", "in_2")
	assert.Equal(t, []string{
		"low a", "low b", "used up a", "payment a buyer@example.com", "payment a buyer@example.com",
	}, mails.sent)

	// The next month is another occasion.
	_, err = db.ExecContext(ctx, `UPDATE billing_notices SET occasion = '2020-01' WHERE notice = $1`, string(NoticeCreditsLow))
	require.NoError(t, err)
	n.NotifyCreditsLow(ctx, "a", 850, 1000)
	assert.Len(t, mails.sent, 6)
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
	n.NotifyCreditsUsedUp(ctx, "a")
	require.Empty(t, mails.sent)

	mails.err = nil
	n.Mailer = mails
	n.NotifyCreditsUsedUp(t.Context(), "a")
	n.NotifyCreditsUsedUp(t.Context(), "a")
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
				n.NotifyCreditsLow(t.Context(), "a", 850, 1000)
				n.NotifyCreditsUsedUp(t.Context(), "a")
				n.NotifyPaymentDue(t.Context(), "buyer@example.com", "a", "in_1")
			})
		})
	}
}
