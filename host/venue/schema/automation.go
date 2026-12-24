package schema

import (
	"errors"
	"fmt"
)

// Automation trigger names: the points around a push and a pull at which a
// local automation fires.
const (
	HookPrePush  = "pre-push"
	HookPostPush = "post-push"
	HookPrePull  = "pre-pull"
	HookPostPull = "post-pull"
)

// Automation action types.
const (
	ActionRunFlow = "run_flow"
	ActionPull    = "pull"
	ActionPush    = "push"
)

// retiredActions are action names this schema does not have, mapped to what
// does the job, so a recipe that names one is told rather than only refused.
var retiredActions = map[string]string{
	"wait_translate": "remove it; `kapi up` pushes, waits for the server's run and pulls the results",
}

// AutomationSpec defines a single local automation rule. Automations group
// one or more actions under a trigger and may be enabled/disabled.
type AutomationSpec struct {
	Name    string         `yaml:"name" json:"name"`
	Trigger string         `yaml:"trigger" json:"trigger"`
	Actions []ActionConfig `yaml:"actions" json:"actions"`
	Enabled *bool          `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

// IsEnabled reports whether the automation is enabled. Defaults to true
// when the field is unset.
func (a AutomationSpec) IsEnabled() bool {
	return a.Enabled == nil || *a.Enabled
}

// Validate checks that this automation rule is well-formed.
func (a AutomationSpec) Validate() error {
	if a.Name == "" {
		return errors.New("name is required")
	}
	if err := ValidateHookTrigger(a.Trigger); err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	for j, action := range a.Actions {
		if err := ValidateActionType(action.Type); err != nil {
			return fmt.Errorf("actions[%d]: %w", j, err)
		}
	}
	return nil
}

// ActionConfig describes a single action in an automation rule.
type ActionConfig struct {
	Type   string            `yaml:"type" json:"type"`
	Config map[string]string `yaml:"config,omitempty" json:"config,omitempty"`
}

// ValidateHookTrigger checks that trigger is one of the known trigger names.
func ValidateHookTrigger(trigger string) error {
	switch trigger {
	case HookPrePush, HookPostPush, HookPrePull, HookPostPull:
		return nil
	}
	return fmt.Errorf("unknown trigger %q (expected one of %q, %q, %q, %q)",
		trigger,
		HookPrePush, HookPostPush, HookPrePull, HookPostPull)
}

// ValidateActionType checks that action is one of the known action names.
func ValidateActionType(action string) error {
	switch action {
	case ActionRunFlow, ActionPull, ActionPush:
		return nil
	}
	if instead, ok := retiredActions[action]; ok {
		return fmt.Errorf("unknown action type %q: %s", action, instead)
	}
	return fmt.Errorf("unknown action type %q (expected one of %q, %q, %q)",
		action,
		ActionRunFlow, ActionPull, ActionPush)
}
