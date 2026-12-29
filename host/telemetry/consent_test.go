//go:build !notelemetry

package telemetry

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/config"
)

func TestConsentOf(t *testing.T) {
	tests := []struct {
		name  string
		store map[string]string
		want  Consent
	}{
		{"an empty configuration", nil, NotAsked},
		{"a yes", map[string]string{KeyConsent: "yes"}, Yes},
		{"a no", map[string]string{KeyConsent: "no"}, No},
		{"an unknown answer", map[string]string{KeyConsent: "maybe"}, NotAsked},
		{"an older kapi that showed its notice", map[string]string{keyNoticeShown: "true"}, NotAsked},
		{"an older kapi with an identifier", map[string]string{KeyMachineID: "11111111-1111-4111-8111-111111111111"}, NotAsked},
		{"an older kapi, turned off", map[string]string{keyEnabled: "false"}, No},
		{"an older kapi, turned on for a shorter list", map[string]string{keyEnabled: "true"}, NotAsked},
		{"a yes, and an off from an older kapi since", map[string]string{KeyConsent: "yes", keyEnabled: "off"}, No},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearLatticeEnv(t)
			for key, value := range tt.store {
				require.NoError(t, config.SetGlobalConfig(key, value))
			}
			assert.Equal(t, tt.want, ConsentOf(loadConfig(t)))
		})
	}
	assert.Equal(t, DefaultConsent, ConsentOf(nil))
}

// Before an answer, a program that records events and starts a send makes no
// identifier, writes no file and sends no request.
func TestNothingIsWrittenOrSentBeforeTheAnswer(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)

	for _, surface := range []string{SurfaceCLI, SurfaceDesktop} {
		c := New(cfg, Options{Surface: surface, Version: "test"})
		assert.Nil(t, c)
		c.Capture(EventCommandRun, map[string]any{"command": "check"})
		c.Capture(EventAppOpened, nil)
		c.Close()
	}
	<-StartFlush(cfg)

	assert.Zero(t, srv.calls.Load())
	for _, dir := range []string{os.Getenv("KAPI_CONFIG_DIR"), os.Getenv("XDG_CACHE_HOME")} {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, entries, "%s", dir)
	}
}

// The identifier is random. The first event after a yes makes it, later events
// use it again, and a no deletes it.
func TestTheIdentifierExistsFromTheFirstEventToTheNo(t *testing.T) {
	cfg := answeredYes(t)
	setBuildInfo(t, "phc_test", "http://127.0.0.1:1")
	stored := func() string { return loadConfig(t).GetString(KeyMachineID) }
	assert.Empty(t, stored(), "a yes alone makes no identifier")

	first := New(cfg, Options{Surface: SurfaceCLI})
	_, err := uuid.Parse(first.distinctID)
	require.NoError(t, err)
	assert.Equal(t, first.distinctID, stored())
	assert.Equal(t, first.distinctID, New(loadConfig(t), Options{Surface: SurfaceDesktop}).distinctID)

	require.NoError(t, SetConsent(cfg, false))
	assert.Empty(t, stored())
	require.NoError(t, SetConsent(cfg, true))
	assert.NotEqual(t, first.distinctID, New(cfg, Options{Surface: SurfaceCLI}).distinctID)
}

// An older kapi made its identifier without asking. A first yes replaces it.
func TestAFirstYesDropsAnOlderIdentifier(t *testing.T) {
	clearLatticeEnv(t)
	require.NoError(t, config.SetGlobalConfig(KeyMachineID, "11111111-1111-4111-8111-111111111111"))
	require.NoError(t, config.SetGlobalConfig(keyNoticeShown, "true"))
	require.NoError(t, config.SetGlobalConfig("language", "nb"))
	require.NoError(t, SetConsent(loadConfig(t), true))

	values, err := config.GlobalConfigValues()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{KeyConsent: "yes", "language": "nb"}, values)
}

// The answer replaces an off of an older kapi, and the question does not come after it.
func TestAnAnswerIsFinalUntilAPersonChangesIt(t *testing.T) {
	clearLatticeEnv(t)
	setBuildInfo(t, "phc_test", "")
	require.NoError(t, config.SetGlobalConfig(keyEnabled, "false"))
	assert.False(t, ShouldAsk(loadConfig(t)))

	require.NoError(t, SetConsent(loadConfig(t), true))
	assert.Equal(t, Yes, ConsentOf(loadConfig(t)))
	assert.False(t, ShouldAsk(loadConfig(t)))

	require.NoError(t, SetConsent(loadConfig(t), false))
	assert.Equal(t, No, ConsentOf(loadConfig(t)))
	assert.False(t, ShouldAsk(loadConfig(t)))
}

// A question without an answer comes back once, at a later start.
func TestAnUnansweredQuestionComesBackOnce(t *testing.T) {
	clearLatticeEnv(t)
	setBuildInfo(t, "phc_test", "")
	for range 2 {
		cfg := loadConfig(t)
		require.True(t, ShouldAsk(cfg))
		require.NoError(t, CountAsk(cfg))
	}
	assert.False(t, ShouldAsk(loadConfig(t)))
	assert.Equal(t, NotAsked, ConsentOf(loadConfig(t)), "no answer is not a no")
}

func TestShouldAskOnlyWhereAYesWouldSend(t *testing.T) {
	assertAsks := func(t *testing.T, want bool) {
		t.Helper()
		assert.Equal(t, want, ShouldAsk(loadConfig(t)))
	}
	for name, set := range map[string]func(t *testing.T){
		"KAPI_TELEMETRY=0":    func(t *testing.T) { t.Setenv(EnvOptOut, "0") },
		"DO_NOT_TRACK=1":      func(t *testing.T) { t.Setenv(EnvDoNotTrack, "1") },
		"CI":                  func(t *testing.T) { t.Setenv(EnvCI, "true") },
		"a build with no key": func(t *testing.T) { setBuildInfo(t, "", "") },
	} {
		t.Run(name, func(t *testing.T) {
			clearLatticeEnv(t)
			setBuildInfo(t, "phc_test", "")
			assertAsks(t, true)
			set(t)
			assertAsks(t, false)
		})
	}
	assert.False(t, ShouldAsk(nil))
}

// KAPI_TELEMETRY turns telemetry off or leaves it to the answer. The answer,
// the count of the questions and the identifier are read whatever its value is.
func TestTheVariableHidesNoStoredValue(t *testing.T) {
	for _, value := range []string{"", "1", "0", "false", "true"} {
		off := value == "0" || value == "false"
		t.Run("KAPI_TELEMETRY="+value, func(t *testing.T) {
			clearLatticeEnv(t)
			setBuildInfo(t, "phc_test", "")
			t.Setenv(EnvOptOut, value)

			require.NoError(t, CountAsk(loadConfig(t)))
			assert.Equal(t, 1, loadConfig(t).GetInt(KeyTimesAsked))
			assert.Equal(t, !off, ShouldAsk(loadConfig(t)), "the question comes once more")
			require.NoError(t, CountAsk(loadConfig(t)))
			assert.Equal(t, 2, loadConfig(t).GetInt(KeyTimesAsked))
			assert.False(t, ShouldAsk(loadConfig(t)), "and then no more")

			require.NoError(t, SetConsent(loadConfig(t), true))
			assert.Equal(t, Yes, ConsentOf(loadConfig(t)))
			assert.Equal(t, !off, Resolve(loadConfig(t)).Enabled)
			id := machineID(loadConfig(t))
			assert.Equal(t, id, machineID(loadConfig(t)), "one identifier for every start")

			require.NoError(t, SetConsent(loadConfig(t), false))
			assert.Equal(t, No, ConsentOf(loadConfig(t)))
			assert.False(t, ShouldAsk(loadConfig(t)), "a no is final")
			assert.Empty(t, loadConfig(t).GetString(KeyMachineID))
		})
	}
}

// Only a person's stored answer counts. A variable with the name of a setting in
// the block `telemetry:` gives no answer, no count and no identifier.
func TestAVariableIsNoAnswer(t *testing.T) {
	clearLatticeEnv(t)
	setBuildInfo(t, "phc_test", "")
	t.Setenv("KAPI_TELEMETRY_CONSENT", "yes")
	t.Setenv("KAPI_TELEMETRY_ENABLED", "true")
	t.Setenv("KAPI_TELEMETRY_TIMES_ASKED", "7")
	t.Setenv("KAPI_TELEMETRY_MACHINE_ID", "one-for-everybody")
	assert.Equal(t, NotAsked, ConsentOf(loadConfig(t)))
	assert.Equal(t, ReasonNotAsked, Resolve(loadConfig(t)).Reason)
	assert.True(t, ShouldAsk(loadConfig(t)))

	require.NoError(t, SetConsent(loadConfig(t), true))
	id := machineID(loadConfig(t))
	assert.NotEqual(t, "one-for-everybody", id)
	assert.Equal(t, id, machineID(loadConfig(t)))

	require.NoError(t, SetConsent(loadConfig(t), false))
	assert.Equal(t, No, ConsentOf(loadConfig(t)), "the variable does not replace a no")
}

// The settings file of the whole computer gives no answer for a person: a yes, a
// count and an identifier in it have no effect.
func TestTheFileOfTheComputerIsNoAnswer(t *testing.T) {
	computerConfig(t, `language: nb
telemetry:
  consent: "yes"
  enabled: "true"
  times_asked: 7
  machine_id: one-for-everybody
`)
	setBuildInfo(t, "phc_test", "")
	assert.Equal(t, "nb", loadConfig(t).Language(), "the file is read")
	assert.Equal(t, NotAsked, ConsentOf(loadConfig(t)))
	assert.Equal(t, ReasonNotAsked, Resolve(loadConfig(t)).Reason)
	assert.Nil(t, New(loadConfig(t), Options{Surface: SurfaceCLI}))
	assert.True(t, ShouldAsk(loadConfig(t)))

	require.NoError(t, SetConsent(loadConfig(t), true))
	require.True(t, Resolve(loadConfig(t)).Enabled)
	id := machineID(loadConfig(t))
	assert.NotEqual(t, "one-for-everybody", id)
	assert.Equal(t, id, machineID(loadConfig(t)))
}

// A no in the settings file of the whole computer turns telemetry off for
// everybody, whatever a person has answered and stored.
func TestANoInTheFileOfTheComputerCountsForEverybody(t *testing.T) {
	for _, content := range []string{
		"telemetry:\n  consent: no\n",
		"telemetry:\n  consent: \"no\"\n",
		"telemetry:\n  consent: false\n",
		"telemetry:\n  enabled: false\n",
	} {
		t.Run(content, func(t *testing.T) {
			computerConfig(t, content)
			setBuildInfo(t, "phc_test", "")
			assertOff := func(answer Consent) {
				t.Helper()
				cfg := loadConfig(t)
				assert.Equal(t, answer, ConsentOf(cfg), "the answer of the person stays readable")
				assert.Equal(t, Status{Reason: ReasonComputerOff}, Resolve(cfg))
				assert.False(t, Available(cfg), "no program offers the choice")
				assert.False(t, ShouldAsk(cfg))
				assert.Nil(t, New(cfg, Options{Surface: SurfaceCLI}))
			}
			assertOff(NotAsked)
			require.NoError(t, CountAsk(loadConfig(t)))
			assertOff(NotAsked)

			require.NoError(t, SetConsent(loadConfig(t), true))
			assertOff(Yes)
			for _, key := range []string{"phc_test", ""} {
				setBuildInfo(t, key, "")
				require.NoError(t, os.MkdirAll(SpoolDir(), 0o700))
				<-StartFlush(loadConfig(t))
				assert.NoDirExists(t, SpoolDir(), "every build deletes what was stored before")
			}
		})
	}
}

// With KAPI_CONFIG_DIR, that directory is the whole configuration.
func TestAConfigurationOfItsOwnReadsNoFileOfTheComputer(t *testing.T) {
	computerConfig(t, "telemetry:\n  consent: no\n")
	setBuildInfo(t, "phc_test", "")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	assert.True(t, Available(loadConfig(t)))
	assert.True(t, ShouldAsk(loadConfig(t)))
}

// A program that cannot count the question does not show it.
func TestCountAskReportsAConfigurationThatCannotBeWritten(t *testing.T) {
	cfg := clearLatticeEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	t.Setenv("KAPI_CONFIG_DIR", filepath.Join(file, "config"))
	require.Error(t, CountAsk(cfg))
}
