package format

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// RenderWithSourceCodes renders runs as model.RenderRunsWith does, with each
// inline code written as the bytes of the code of the same kind and id in
// source. text writes a text run for the format; nil writes it verbatim.
//
// source is the content the reader read from the file (Block.SourceAsRead),
// so an inline code reaches the output only as markup the file already held.
// A code in runs that source does not hold is an error naming the code: a
// translation from a server, a model or another file can carry a code whose
// data the file never had, such as a <script> element. The writer refuses the
// block with it (RefuseBlock).
func RenderWithSourceCodes(runs, source []model.Run, text func(b *strings.Builder, s string)) (string, error) {
	held := map[string]string{}
	indexSourceCodes(held, source)
	resolved, err := withSourceCodes(runs, held)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	model.RenderRunsWith(&b, resolved, &model.RunRenderer{Text: text})
	return b.String(), nil
}

// sourceCodeKey names a code by its kind and id.
func sourceCodeKey(r model.Run) (string, bool) {
	switch r.Kind() {
	case model.RunKindPh:
		return "ph:" + r.Ph.ID, true
	case model.RunKindPcOpen:
		return "pc-open:" + r.PcOpen.ID, true
	case model.RunKindPcClose:
		return "pc-close:" + r.PcClose.ID, true
	case model.RunKindSub:
		return "sub:" + r.Sub.ID, true
	case model.RunKindText, model.RunKindPlural, model.RunKindSelect:
		// Not codes. A plural or select holds codes in its forms, which
		// the callers walk.
	}
	return "", false
}

func codeBytes(r model.Run) string {
	switch r.Kind() {
	case model.RunKindPh:
		return r.Ph.Data
	case model.RunKindPcOpen:
		return r.PcOpen.Data
	case model.RunKindPcClose:
		return r.PcClose.Data
	case model.RunKindSub:
		return r.Sub.Ref
	case model.RunKindText, model.RunKindPlural, model.RunKindSelect:
		// Not codes: codeBytes is asked only for a run sourceCodeKey keys.
	}
	return ""
}

// indexSourceCodes records the bytes of every code in runs, inside plural
// and select branches too. The first code of a key wins.
func indexSourceCodes(held map[string]string, runs []model.Run) {
	for _, r := range runs {
		if key, ok := sourceCodeKey(r); ok {
			if _, seen := held[key]; !seen {
				held[key] = codeBytes(r)
			}
			continue
		}
		switch r.Kind() {
		case model.RunKindPlural:
			for _, form := range r.Plural.Forms {
				indexSourceCodes(held, form)
			}
		case model.RunKindSelect:
			for _, c := range r.Select.Cases {
				indexSourceCodes(held, c)
			}
		case model.RunKindText, model.RunKindPh, model.RunKindPcOpen, model.RunKindPcClose, model.RunKindSub:
			// Text holds no code, and a code was recorded above.
		}
	}
}

// withSourceCodes returns a copy of runs with each code's bytes taken from
// held, or an error for the first code held does not have.
func withSourceCodes(runs []model.Run, held map[string]string) ([]model.Run, error) {
	out := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		key, isCode := sourceCodeKey(r)
		switch {
		case isCode:
			data, ok := held[key]
			if !ok {
				return nil, fmt.Errorf("inline code %s is not in the source", key)
			}
			out = append(out, withCodeBytes(r, data))
		case r.Kind() == model.RunKindPlural:
			p := *r.Plural
			p.Forms = make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for f, form := range r.Plural.Forms {
				resolved, err := withSourceCodes(form, held)
				if err != nil {
					return nil, err
				}
				p.Forms[f] = resolved
			}
			out = append(out, model.Run{Plural: &p})
		case r.Kind() == model.RunKindSelect:
			s := *r.Select
			s.Cases = make(map[string][]model.Run, len(r.Select.Cases))
			for k, c := range r.Select.Cases {
				resolved, err := withSourceCodes(c, held)
				if err != nil {
					return nil, err
				}
				s.Cases[k] = resolved
			}
			out = append(out, model.Run{Select: &s})
		default:
			out = append(out, r)
		}
	}
	return out, nil
}

func withCodeBytes(r model.Run, data string) model.Run {
	switch r.Kind() {
	case model.RunKindPh:
		ph := *r.Ph
		ph.Data = data
		return model.Run{Ph: &ph}
	case model.RunKindPcOpen:
		pc := *r.PcOpen
		pc.Data = data
		return model.Run{PcOpen: &pc}
	case model.RunKindPcClose:
		pc := *r.PcClose
		pc.Data = data
		return model.Run{PcClose: &pc}
	case model.RunKindSub:
		sub := *r.Sub
		sub.Ref = data
		return model.Run{Sub: &sub}
	case model.RunKindText, model.RunKindPlural, model.RunKindSelect:
		// Not codes: they carry no code bytes.
	}
	return r
}
