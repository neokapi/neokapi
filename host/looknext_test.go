package host

import (
	"testing"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/host/screens"
	"github.com/stretchr/testify/assert"
)

func TestLookNext(t *testing.T) {
	steps := func(s screens.OverviewStepState) []screentypes.OverviewStepDTO {
		s.Checked = true
		return screens.OverviewSteps(s)
	}
	tests := []struct {
		name string
		m    LookProject
		next string
		line string
	}{
		{
			name: "no content",
			m:    LookProject{Source: &SourceCoverage{}},
			next: "kapi add <pattern>",
		},
		{
			name: "suggestions waiting",
			m:    LookProject{Suggests: 2, Steps: steps(screens.OverviewStepState{Awaiting: 2})},
			next: "kapi rules",
			line: "Decide with `kapi rules`. See a file with `" + CmdExplain + " <path>`.",
		},
		{
			name: "findings that fail",
			m:    LookProject{Failing: 3, Steps: steps(screens.OverviewStepState{Failing: 3})},
			next: "kapi fix",
			line: "Fix what fails with `kapi fix`. See a file with `" + CmdExplain + " <path>`.",
		},
		{
			name: "no assistant connected",
			m:    LookProject{Steps: steps(screens.OverviewStepState{Shared: true})},
			next: "kapi connect",
			line: "Connect your assistant with `kapi connect`. See a file with `" + CmdExplain + " <path>`.",
		},
		{
			name: "rules kept on this machine",
			m:    LookProject{Steps: steps(screens.OverviewStepState{Connected: true})},
			next: "kapi init --server",
			line: "Share the rules: connect the project to a server with `kapi init --server`. See a file with `" + CmdExplain + " <path>`.",
		},
		{
			name: "steps taken, findings fail",
			m:    LookProject{Failing: 1},
			next: "kapi fix",
		},
		{
			name: "steps taken, nothing fails",
			m:    LookProject{},
			next: "kapi check",
			line: "Check with `kapi check`. See a file with `" + CmdExplain + " <path>`.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.m
			m.Next = lookNext(&m)
			assert.Equal(t, tt.next, m.Next)
			if tt.line != "" {
				assert.Equal(t, tt.line, m.NextLine())
			}
		})
	}
}

func TestConnectHostState(t *testing.T) {
	kept := ConnectFile{Kind: ConnectMCP, Action: ConnectKept}
	refreshed := ConnectFile{Kind: ConnectSkill, Action: ConnectUpdated, refreshed: true, outdated: true}
	tests := []struct {
		name  string
		files []ConnectFile
		want  string
	}{
		{"every file kept", []ConnectFile{kept, {Kind: ConnectSkill, Action: ConnectKept}}, "connected"},
		{"a hook waiting for a person", []ConnectFile{kept, {Kind: ConnectHook, Action: ConnectPending}}, "connected"},
		{"a skill of an older release", []ConnectFile{kept, refreshed}, "outdated"},
		{"a skill of a development build", []ConnectFile{kept, {Kind: ConnectSkill, Action: ConnectUpdated, refreshed: true}}, "connected"},
		{"a file to create", []ConnectFile{kept, {Kind: ConnectSkill, Action: ConnectCreated}}, "not_connected"},
		{"a file to create beside one to refresh", []ConnectFile{refreshed, {Kind: ConnectMCP, Action: ConnectCreated}}, "not_connected"},
		{"a configuration with no server called kapi", []ConnectFile{{Kind: ConnectMCP, Action: ConnectUpdated}}, "not_connected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ConnectHost{Files: tt.files}.State())
		})
	}
}
