package surface

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestDecodeAndValidate(t *testing.T) {
	var p Profile
	require.NoError(t, yaml.Unmarshal([]byte(`
form_factor: phone
modality: screen
slots:
  button: {max_chars: 20, max_lines: 1}
  heading: {max_chars: 40, fails: true}
  toast: {max_chars: 60, fails: true, advisory: true}
measure: {width_px: 360, font_family: Inter, font_size: 14}
`), &p))
	require.NoError(t, p.Validate("surfaces.phone"))
	assert.Equal(t, []string{"button", "heading", "toast"}, p.Kinds())
	assert.False(t, p.Slots["button"].FailsCheck(), "guidance reports unless marked")
	assert.True(t, p.Slots["heading"].FailsCheck())
	assert.False(t, p.Slots["toast"].FailsCheck(), "advisory beside fails still wins")
	assert.Equal(t, 360, p.Measure.WidthPx)

	for name, tc := range map[string]struct {
		p    Profile
		want string
	}{
		"modality":    {Profile{Modality: "print"}, "modality"},
		"form factor": {Profile{FormFactor: "Big Phone"}, "form_factor"},
		"empty slot":  {Profile{Slots: map[string]Slot{"button": {}}}, "slots.button"},
		"negative":    {Profile{Slots: map[string]Slot{"button": {MaxChars: -1}}}, "negative"},
		"bad kind":    {Profile{Slots: map[string]Slot{"Button": {MaxChars: 3}}}, "slot kind"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.p.Validate("surfaces.x")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestKindFromKey(t *testing.T) {
	p := &Profile{Slots: map[string]Slot{"button": {MaxChars: 20}, "heading": {MaxChars: 40}}}
	assert.Equal(t, "button", p.KindFromKey("button.save"))
	assert.Equal(t, "button", p.KindFromKey("buttons/save"), "a plural segment reads as its singular")
	assert.Equal(t, "heading", p.KindFromKey("heading_intro"))
	assert.Empty(t, p.KindFromKey("label.name"), "a kind the profile does not declare")
	assert.Empty(t, p.KindFromKey("button"), "a key with one segment names no kind")
	var none *Profile
	assert.Empty(t, none.KindFromKey("button.save"))
}

func TestDigestFollowsTheGuidance(t *testing.T) {
	a := &Profile{ID: "phone", Slots: map[string]Slot{"button": {MaxChars: 20}}}
	b := a.Clone()
	assert.Equal(t, a.Digest(), b.Digest())
	b.Slots["button"] = Slot{MaxChars: 20, Fails: true}
	assert.NotEqual(t, a.Digest(), b.Digest())
	assert.Equal(t, 20, a.Slots["button"].MaxChars, "Clone copies the slots")
}
