package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// signInLimits are how many codes the sign-in page sends, and how many it lets people
// try. The counters are in the SessionStore, so all server instances share them. A limit
// on an address alone lets a stranger use it up, so one client gets only a part of it.
type signInLimits struct {
	// CodesPerAddress is the number of codes that one mailbox gets in an hour. In a day
	// it gets two and a half times as many, and one client can ask for half of them.
	CodesPerAddress int
	// CodesPerIP is the number of codes that one client can ask for in an hour.
	CodesPerIP int
	// TriesPerAddress is the number of codes that can be tried for one address in an
	// hour. It is divided as CodesPerAddress is.
	TriesPerAddress int
	// TriesPerIP is the number of codes and passkeys that one client can try in an hour.
	TriesPerIP int
}

// loadSignInLimits reads the limits from the environment, over the defaults.
func loadSignInLimits() signInLimits {
	return signInLimits{
		CodesPerAddress: rlEnvInt("BOWRAIN_RL_SIGNIN_CODES_PER_ADDRESS", 10),
		CodesPerIP:      rlEnvInt("BOWRAIN_RL_SIGNIN_CODES_PER_IP", 30),
		TriesPerAddress: rlEnvInt("BOWRAIN_RL_SIGNIN_TRIES_PER_ADDRESS", 20),
		TriesPerIP:      rlEnvInt("BOWRAIN_RL_SIGNIN_TRIES_PER_IP", 60),
	}
}

// signInLimit is one counter and its limit.
type signInLimit struct {
	key    string
	max    int
	window time.Duration
}

// limitsOn returns the counters for a client that does something for an address. kind is
// "code" for a code that is sent, and "try" for one that is tried.
func limitsOn(kind, email, ip string, perAddress, perIP int) []signInLimit {
	mailbox, client := kind+":a:"+digest(mailboxOf(email)), digest(networkOf(ip))
	return []signInLimit{
		// The narrow limits come first: a client that is over its own limit does not use
		// up the limit of the address.
		{kind + ":i:" + client, perIP, time.Hour},
		{mailbox + ":" + client, max(perAddress/2, 1), time.Hour},
		{mailbox + ":h", perAddress, time.Hour},
		{mailbox + ":d", perAddress * 5 / 2, 24 * time.Hour},
	}
}

func (l signInLimits) codes(email, ip string) []signInLimit {
	return limitsOn("code", email, ip, l.CodesPerAddress, l.CodesPerIP)
}

func (l signInLimits) tries(email, ip string) []signInLimit {
	return limitsOn("try", email, ip, l.TriesPerAddress, l.TriesPerIP)
}

func (l signInLimits) passkeys(ip string) []signInLimit {
	return []signInLimit{{"try:i:" + digest(networkOf(ip)), l.TriesPerIP, time.Hour}}
}

// spend counts one use against each limit. It stops at the first that is used up, and
// returns the time until that one starts again; zero means that none is.
func (s *Server) spend(ctx context.Context, limits []signInLimit) (time.Duration, error) {
	for _, l := range limits {
		n, resets, err := s.SessionStore.Count(ctx, prefixSignInLimit+l.key, l.window)
		if err != nil {
			return 0, err
		}
		if n > int64(l.max) {
			return max(resets, time.Second), nil
		}
	}
	return 0, nil
}

// forgiveAddress starts the counters of an address again, after its owner signed in. The
// counter of the client stays: it also counts what the client did with other addresses.
func (s *Server) forgiveAddress(ctx context.Context, email, ip string) {
	for _, l := range append(s.signInLimits.codes(email, ip)[1:], s.signInLimits.tries(email, ip)[1:]...) {
		_ = s.SessionStore.Delete(ctx, prefixSignInLimit+l.key)
	}
}

// normalEmail is an address as the sign-in compares it.
func normalEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// mailboxOf returns one name for the addresses that lead to the same mailbox, so that a
// limit on a mailbox counts them together. It is for limits only: two accounts can have
// two such addresses.
func mailboxOf(email string) string {
	name, domain, _ := strings.Cut(normalEmail(email), "@")
	name, _, _ = strings.Cut(name, "+")
	if domain == "gmail.com" || domain == "googlemail.com" {
		name, domain = strings.ReplaceAll(name, ".", ""), "gmail.com"
	}
	return name + "@" + domain
}

// networkOf returns what a limit counts as one client: an IPv4 address, or the /64 that
// one IPv6 customer usually has.
func networkOf(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is6() {
		if net, err := addr.WithZone("").Prefix(64); err == nil {
			return net.String()
		}
	}
	return addr.String()
}

// digest keeps addresses out of the names of the keys.
func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

// inSeconds rounds a waiting time up to whole seconds.
func inSeconds(d time.Duration) int {
	return max(int((d+time.Second-1)/time.Second), 0)
}

// retryAfter is a waiting time as the Retry-After header has it.
func retryAfter(d time.Duration) string { return strconv.Itoa(inSeconds(d)) }
