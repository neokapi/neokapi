package workspace

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Admitted markers. A remote that governs what it holds (Governed) judges
// each operation when it accepts it and records two things: a verdict in the
// log for each one it keeps as a suggestion (OpGateVerdict), and an admitted
// marker for each judged operation it lets take effect, in a judgement object
// under RemoteJudgedDir. A workspace pulling from such a remote applies them
// as they stand and judges nothing: a judged operation the remote holds takes
// effect only when a marker names it, and stands as a suggestion otherwise
// (Sync.Pull).

// judgementPayload is a judgement object: the operations it marks admitted.
type judgementPayload struct {
	Judged []string `json:"judged"`
}

// JudgementName is the object a judgement first recorded as id, by writer,
// is kept in.
func JudgementName(writer, id string) string {
	return RemoteJudgedDir + writer + "/" + id + ".json"
}

// EncodeJudgement returns the judgement object marking ids admitted.
func EncodeJudgement(ids []string) ([]byte, error) {
	judged := slices.Clone(ids)
	slices.Sort(judged)
	data, err := json.Marshal(judgementPayload{Judged: slices.Compact(judged)})
	if err != nil {
		return nil, fmt.Errorf("workspace: encode a judgement: %w", err)
	}
	return data, nil
}

// DecodeJudgement reads the operations a judgement object marks admitted. An
// object that does not read is an error, so no marker is guessed.
func DecodeJudgement(data []byte) ([]string, error) {
	var body judgementPayload
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("workspace: read a judgement: %w", err)
	}
	for _, id := range body.Judged {
		if !ValidOpID(id) {
			return nil, fmt.Errorf("workspace: a judgement names %q, which is not an operation id", id)
		}
	}
	return body.Judged, nil
}
