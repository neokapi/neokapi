package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/workspace"
)

// Project settings (core/projectdb) are a projection of the log like the other
// context stores: a settings.write operation puts and removes values by name,
// and the projector applies it to the project_setting table.

// KindSettings puts and removes project settings.
const KindSettings = "settings.write"

// Settings writes a project's settings through the projector.
type Settings struct {
	p  *Projector
	to sink
}

// Settings returns the writer of the project's settings, nil when the
// projector is bound to no context database.
func (p *Projector) Settings() *Settings {
	if p.st.Raw == nil {
		return nil
	}
	return &Settings{p: p, to: p}
}

// Put writes one setting, replacing any previous value.
func (s *Settings) Put(ctx context.Context, name, value string) error {
	return s.Write(ctx, map[string]string{name: value}, nil)
}

// Delete removes settings by name. Removing one never written changes nothing.
func (s *Settings) Delete(ctx context.Context, names ...string) error {
	return s.Write(ctx, nil, names)
}

// Write puts and removes settings as one operation. A name both put and
// removed is removed.
func (s *Settings) Write(ctx context.Context, put map[string]string, remove []string) error {
	st, err := settingsStep(put, remove)
	if err != nil {
		return err
	}
	return s.to.put(ctx, KindSettings, st)
}

func settingsStep(put map[string]string, remove []string) (step, error) {
	if len(put) == 0 && len(remove) == 0 {
		return step{}, errors.New("projector: a settings write puts or removes a setting")
	}
	for name := range put {
		if name == "" {
			return step{}, errors.New("projector: a setting has a name")
		}
	}
	s := step{PutSettings: maps.Clone(put), DeleteSettings: slices.Clone(remove)}
	for _, name := range remove {
		delete(s.PutSettings, name)
	}
	if len(s.PutSettings) == 0 {
		s.PutSettings = nil
	}
	return s, nil
}

// SettingsWrite returns the settings.write operation of project key that puts
// and removes settings, as recorded at at. It is for a writer outside the
// project's checkouts, which records the operation in the log a checkout
// merges, as TermsWrite and VoiceWrite are. The operation has no ID; the
// writer names it when recording it.
func SettingsWrite(key workspace.ProjectKey, at time.Time, origin Origin, put map[string]string, remove []string) (workspace.Op, error) {
	s, err := settingsStep(put, remove)
	if err != nil {
		return workspace.Op{}, err
	}
	at = at.UTC()
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{s}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", KindSettings, err)
	}
	return workspace.Op{Project: key, Kind: KindSettings, Payload: body, At: at}, nil
}

// SettingsAsOf folds the settings writes the log accepted at or before an
// instant into the settings the project held then, by name, as the projector
// applies them. The zero instant folds the whole log. A venue that holds the
// log and no settings store of its own reads its settings here.
func SettingsAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (map[string]string, error) {
	ops, err := projectOps(ctx, log, key, KindSettings, at)
	if err != nil {
		return nil, err
	}
	held := map[string]string{}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, err
		}
		for _, s := range steps {
			maps.Copy(held, s.PutSettings)
			for _, name := range s.DeleteSettings {
				delete(held, name)
			}
		}
	}
	return held, nil
}

// SettingNames returns the names a settings.write operation puts or removes,
// reading its steps from log when they sit in a blob. A venue reads it to
// keep a namespace of settings to the writers it owns.
func SettingNames(ctx context.Context, log LogReader, op workspace.Op) ([]string, error) {
	if op.Kind != KindSettings {
		return nil, nil
	}
	steps, _, err := decodeSteps(ctx, log, op)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range steps {
		names = append(names, slices.Sorted(maps.Keys(s.PutSettings))...)
		names = append(names, s.DeleteSettings...)
	}
	return names, nil
}

// SettingsFirstWritten names, for each setting the project holds now, the
// operation that first put it since it was last removed: the write that
// created what the setting holds. A venue attributes a setting to the writer
// of that operation.
func SettingsFirstWritten(ctx context.Context, log LogReader, key workspace.ProjectKey) (map[string]string, error) {
	ops, err := projectOps(ctx, log, key, KindSettings, time.Time{})
	if err != nil {
		return nil, err
	}
	first := map[string]string{}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, err
		}
		for _, s := range steps {
			for name := range s.PutSettings {
				if _, held := first[name]; !held {
					first[name] = op.ID
				}
			}
			for _, name := range s.DeleteSettings {
				delete(first, name)
			}
		}
	}
	return first, nil
}

// applySettings writes one settings step into the project_setting table.
func (p *Projector) applySettings(ctx context.Context, s step) error {
	raw := p.st.Raw
	if raw == nil {
		return errNoSubsystem
	}
	tx, err := raw.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("projector: write settings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, name := range slices.Sorted(maps.Keys(s.PutSettings)) {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO project_setting (name, value) VALUES (?, ?)
ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, s.PutSettings[name]); err != nil {
			return fmt.Errorf("projector: write setting %q: %w", name, err)
		}
	}
	for _, name := range s.DeleteSettings {
		if _, err := tx.ExecContext(ctx, `DELETE FROM project_setting WHERE name = ?`, name); err != nil {
			return fmt.Errorf("projector: remove setting %q: %w", name, err)
		}
	}
	return tx.Commit()
}
