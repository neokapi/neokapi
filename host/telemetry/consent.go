package telemetry

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/host/config"
)

// Consent is a person's answer to the question whether kapi may send usage
// data. The command line and Kapi Desktop share one answer, in the kapi
// configuration file.
type Consent string

// The three states of the answer.
const (
	NotAsked Consent = "not_asked"
	Yes      Consent = "yes"
	No       Consent = "no"
)

// DefaultConsent is the state of a configuration without an answer. While the
// state is NotAsked, kapi makes no identifier, stores no event and sends
// nothing.
const DefaultConsent = NotAsked

// maxAsks is how often the question comes without an answer: at one start and
// once more at a later one. The command line and Kapi Desktop count together.
const maxAsks = 2

// Config keys in the kapi configuration file (~/.config/kapi/kapi.yaml).
const (
	// KeyConsent stores the answer: "yes" or "no". Absent means not asked.
	KeyConsent = "telemetry.consent"
	// KeyTimesAsked counts the questions that have had no answer.
	KeyTimesAsked = "telemetry.times_asked"
	// KeyMachineID stores the random identifier, from the first event after a
	// yes until a no.
	KeyMachineID = "telemetry.machine_id"
)

// Keys of kapi versions that sent usage data unless a person turned it off.
// An "off" under keyEnabled counts as a no. An "on" counts as not asked: the
// list of what kapi sends has grown since. The first answer removes both keys.
const (
	keyEnabled     = "telemetry.enabled"
	keyNoticeShown = "telemetry.notice_shown"
)

// ConsentOf returns the answer in cfg, or DefaultConsent when there is none.
// cfg may be nil.
func ConsentOf(cfg *config.AppConfig) Consent {
	if cfg == nil {
		return DefaultConsent
	}
	if configOff(cfg.GetString(keyEnabled)) {
		return No
	}
	switch Consent(strings.ToLower(strings.TrimSpace(cfg.GetString(KeyConsent)))) {
	case Yes:
		return Yes
	case No:
		return No
	default:
		return DefaultConsent
	}
}

// SetConsent stores a person's answer in the kapi configuration file and in
// cfg, which may be nil. A no deletes the identifier and every event that has
// not been sent. A first yes deletes them too, so that nothing from before the
// answer is ever sent.
func SetConsent(cfg *config.AppConfig, yes bool) error {
	before := ConsentOf(cfg)
	answer := No
	if yes {
		answer = Yes
	}
	if !yes || before != Yes {
		DiscardSpool()
		if err := unset(cfg, KeyMachineID); err != nil {
			return err
		}
	}
	if err := config.SetGlobalConfig(KeyConsent, string(answer)); err != nil {
		return fmt.Errorf("store the answer: %w", err)
	}
	if cfg != nil {
		cfg.Set(KeyConsent, string(answer))
	}
	for _, key := range []string{keyEnabled, keyNoticeShown, KeyTimesAsked} {
		if err := unset(cfg, key); err != nil {
			return err
		}
	}
	return nil
}

// ShouldAsk reports whether a program may show the question now: this build can
// send, no environment switch turns telemetry off, there is no answer yet, and
// the question has not come maxAsks times.
func ShouldAsk(cfg *config.AppConfig) bool {
	return cfg != nil && Resolve(cfg).Reason == ReasonNotAsked && cfg.GetInt(KeyTimesAsked) < maxAsks
}

// CountAsk records that a program is about to show the question. A program that
// cannot record it must not show it, because it would come at every start.
func CountAsk(cfg *config.AppConfig) error {
	n := cfg.GetInt(KeyTimesAsked) + 1
	if err := config.SetGlobalConfig(KeyTimesAsked, strconv.Itoa(n)); err != nil {
		return err
	}
	cfg.Set(KeyTimesAsked, n)
	return nil
}

// unset removes key from the configuration file and from cfg.
func unset(cfg *config.AppConfig, key string) error {
	if _, err := config.UnsetGlobalConfig(key); err != nil {
		return fmt.Errorf("remove %s: %w", key, err)
	}
	if cfg != nil && cfg.GetString(key) != "" {
		cfg.Set(key, "")
	}
	return nil
}

// configOff reports whether a stored telemetry.enabled value means "off".
func configOff(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "off", "no":
		return true
	default:
		return false
	}
}
