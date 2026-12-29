package server

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
)

// auditRow is an entry of the audit log with the place its text stands at now.
type auditRow struct {
	bevent.AuditEntry
	// Former are the people of the entry whose accounts were deleted, by id.
	Former []string `json:"former,omitempty"`
	// At is the one text or document the entry is about, for a link to it. It
	// is absent for an entry about several, and for one that is gone.
	At *auditPlace `json:"at,omitempty"`
}

// auditPlace is a text or a document as a link to it names it.
type auditPlace struct {
	Stream  string `json:"stream"`
	Doc     string `json:"doc"`
	Block   string `json:"block,omitempty"`
	Edition string `json:"edition,omitempty"`
}

// auditSubject is what an entry recorded about its text.
type auditSubject struct {
	block, item, stream, edition string
}

func auditSubjectOf(e bevent.AuditEntry) auditSubject {
	var data map[string]string
	if e.ProjectID == "" || json.Unmarshal([]byte(e.Data), &data) != nil {
		return auditSubject{}
	}
	sub := auditSubject{stream: data["stream"], edition: data["locale"]}
	switch ids := platev.BlockIDs(platev.Event{Data: data}); {
	case len(ids) == 1:
		sub.block = ids[0]
	case len(ids) == 0 && e.ResourceType == "block":
		sub.block = e.ResourceID
	default:
		// A list of several documents is the name of none.
		sub.item = cmp.Or(data["item_name"], data["items"])
	}
	return sub
}

// auditPeople returns the entries as a reader gets them. The log keeps what an entry
// recorded, also for a person whose account was deleted since. A reader gets no names
// or email addresses from it, and no address or browser of a former member.
func (s *Server) auditPeople(ctx context.Context, entries []bevent.AuditEntry) ([]auditRow, error) {
	rows := make([]auditRow, len(entries))
	people := make([][]string, len(entries))
	data := make([]map[string]string, len(entries))
	for i, e := range entries {
		rows[i].AuditEntry = e
		_ = json.Unmarshal([]byte(e.Data), &data[i])
		people[i] = []string{e.Actor, data[i]["from_user"], data[i]["to_user"]}
		if strings.HasSuffix(e.ResourceType, "_member") {
			people[i] = append(people[i], e.ResourceID)
		}
	}
	former := map[string]bool{}
	if s.AuthStore != nil {
		ids := slices.Concat(people...)
		slices.Sort(ids)
		var err error
		if former, err = s.AuthStore.DeletedAccounts(ctx, slices.Compact(ids)); err != nil {
			return nil, err
		}
	}
	for i := range rows {
		for _, id := range people[i] {
			if former[id] && !slices.Contains(rows[i].Former, id) {
				rows[i].Former = append(rows[i].Former, id)
			}
		}
		if former[rows[i].Actor] {
			rows[i].IP, rows[i].UserAgent = "", ""
		}
		if len(data[i]) == 0 {
			continue
		}
		shown := platev.WithoutNames(data[i])
		// An older entry of an agent can have the name of its member.
		if name := shown[platev.DataActorName]; name != "" && shown[platev.DataActorKind] == string(platev.ContextActorAgent) &&
			(former[rows[i].Actor] || name == s.personName(ctx, rows[i].Actor)) {
			delete(shown, platev.DataActorName)
		}
		for id, name := range map[string]string{"from_user": "from_name", "to_user": "to_name"} {
			if user := data[i][id]; user != "" && !former[user] {
				if current := s.personName(ctx, user); current != "" {
					shown[name] = current
				}
			}
		}
		text, err := json.Marshal(shown)
		if err != nil {
			return nil, err
		}
		rows[i].Data = string(text)
	}
	return rows, nil
}

// auditRows finds where the texts of a page of the log stand now. It reads each
// project on the page a fixed number of times.
func (s *Server) auditRows(ctx context.Context, entries []bevent.AuditEntry) ([]auditRow, error) {
	rows, err := s.auditPeople(ctx, entries)
	if err != nil {
		return nil, err
	}
	subjects := make([]auditSubject, len(entries))
	blocks, items := map[string][]string{}, map[string][]string{}
	for i, e := range entries {
		sub := auditSubjectOf(e)
		subjects[i] = sub
		if sub.block != "" {
			blocks[e.ProjectID] = append(blocks[e.ProjectID], sub.block)
		} else if sub.item != "" {
			items[e.ProjectID] = append(items[e.ProjectID], sub.item)
		}
	}
	reader, ok := s.ContentStore.(platstore.TextPlaceReader)
	if !ok {
		return rows, nil
	}
	type key struct{ project, block, item string }
	places := map[key][]platstore.TextPlace{}
	for project, ids := range blocks {
		found, err := reader.BlockPlaces(ctx, project, ids)
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			k := key{project: project, block: p.BlockID}
			places[k] = append(places[k], p)
		}
	}
	for project, names := range items {
		found, err := reader.ItemPlaces(ctx, project, names)
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			k := key{project: project, item: p.ItemName}
			places[k] = append(places[k], p)
		}
	}
	written := map[string]map[string]bool{}
	for i, sub := range subjects {
		k := key{project: entries[i].ProjectID, block: sub.block}
		if sub.block == "" {
			k.item = sub.item
		}
		p := placeOnStream(places[k], sub.stream)
		if p == nil {
			continue
		}
		rows[i].At = &auditPlace{Stream: p.Stream, Doc: p.ItemName, Block: p.Unit}
		if sub.edition == "" {
			continue
		}
		languages, read := written[k.project]
		if !read {
			proj, err := s.ContentStore.GetProject(ctx, k.project)
			if err != nil {
				return nil, err
			}
			languages = map[string]bool{}
			for _, l := range proj.TargetLanguages {
				languages[string(l)] = true
			}
			written[k.project] = languages
		}
		// A document has no edition in its own language, nor in one the project
		// no longer writes.
		if languages[sub.edition] {
			rows[i].At.Edition = sub.edition
		}
	}
	return rows, nil
}

// placeOnStream picks the place on the stream an entry names. An entry that
// names none may be about any stream, so it has a place only where a single
// one holds the text.
func placeOnStream(places []platstore.TextPlace, stream string) *platstore.TextPlace {
	if stream == "" && len(places) == 1 {
		return &places[0]
	}
	for i := range places {
		if places[i].Stream == stream {
			return &places[i]
		}
	}
	return nil
}
