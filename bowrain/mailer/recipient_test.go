package mailer

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingMailServer answers SMTP and refuses every recipient, naming the
// address as mail servers do.
func refusingMailServer(t *testing.T) (host string, port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "220 mail.example.com ESMTP\r\n")
		for lines := bufio.NewScanner(conn); lines.Scan(); {
			answer := "250 ok\r\n"
			if to, ok := strings.CutPrefix(lines.Text(), "RCPT TO:"); ok {
				answer = "550 5.1.1 " + strings.ToUpper(to) + ": Recipient address rejected\r\n"
			}
			_, _ = io.WriteString(conn, answer)
		}
	}()
	addr, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return "127.0.0.1", addr.Port
}

type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

func TestSendErrorNamesNoAddress(t *testing.T) {
	host, port := refusingMailServer(t)
	smtp := NewSMTPSender(SMTPConfig{Host: host + ":" + strconv.Itoa(port), From: "bowrain@example.com"})
	resend := NewResendSender("key", "bowrain@example.com")
	resend.client = &http.Client{Transport: answer(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusUnprocessableEntity, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("refused: " + string(body)))}, nil
	})}

	for name, tc := range map[string]struct {
		send func(to string) error
		to   string
		says string
	}{
		"smtp":                       {func(to string) error { return smtp.Send(t.Context(), to, "Hello", "text") }, "ada@example.net", "Recipient address rejected"},
		"smtp, no email address":     {func(to string) error { return smtp.Send(t.Context(), to, "Hello", "text") }, "ada example.net", "set To"},
		"resend":                     {func(to string) error { return resend.Send(t.Context(), to, "Hello", "text") }, "ada@example.net", "422"},
		"resend, no email address":   {func(to string) error { return resend.Send(t.Context(), to, "Hello", "text") }, "ada example.net", "422"},
		"resend, a name and address": {func(to string) error { return resend.Send(t.Context(), to, "Hello", "text") }, "Ada <ada@example.net>", "422"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.send(tc.to)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.says)
			assert.NotContains(t, strings.ToLower(err.Error()), "example.net")
		})
	}
}
