package pluginhost

import (
	"encoding/json"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	"github.com/neokapi/neokapi/core/venue/connector"
)

// ConflictMessages are conflicts as a venue plugin's response carries them.
func ConflictMessages(conflicts []connector.ContextConflict) []*pb.ContextConflict {
	version := func(v connector.ConflictVersion) *pb.ConflictVersion {
		return &pb.ConflictVersion{Entry: v.Entry, Value: string(v.Value), By: v.By}
	}
	var out []*pb.ContextConflict
	for _, c := range conflicts {
		m := &pb.ContextConflict{Name: c.Name, Kind: c.Kind, Id: c.ID, Removed: c.Removed}
		for _, f := range c.Fields {
			m.Fields = append(m.Fields, &pb.ConflictField{Field: f.Field, Key: f.Key, Yours: version(f.Yours), Theirs: version(f.Theirs)})
		}
		out = append(out, m)
	}
	return out
}

func conflictsIn(messages []*pb.ContextConflict) []connector.ContextConflict {
	version := func(v *pb.ConflictVersion) connector.ConflictVersion {
		return connector.ConflictVersion{Entry: v.GetEntry(), Value: json.RawMessage(v.GetValue()), By: v.GetBy()}
	}
	var out []connector.ContextConflict
	for _, m := range messages {
		c := connector.ContextConflict{Name: m.GetName(), Kind: m.GetKind(), ID: m.GetId(), Removed: m.GetRemoved()}
		for _, f := range m.GetFields() {
			c.Fields = append(c.Fields, connector.ConflictField{Field: f.GetField(), Key: f.GetKey(), Yours: version(f.GetYours()), Theirs: version(f.GetTheirs())})
		}
		out = append(out, c)
	}
	return out
}

// RefusedPush is the status a plugin answers a push with while somebody has to
// choose between two versions. Its details carry them, so kapi reports them as
// if the refusal were its own.
func RefusedPush(err *connector.BothChangedError) error {
	refused := status.New(codes.FailedPrecondition, err.Error())
	detailed, derr := refused.WithDetails(&pb.ContextExchange{Conflicts: ConflictMessages(err.Conflicts)})
	if derr != nil {
		return refused.Err()
	}
	return detailed.Err()
}

// bothChangedIn is the refusal a status carries, nil when it carries none.
func bothChangedIn(st *status.Status) *connector.BothChangedError {
	for _, d := range st.Details() {
		if c, ok := d.(*pb.ContextExchange); ok && len(c.GetConflicts()) > 0 {
			return &connector.BothChangedError{Conflicts: conflictsIn(c.GetConflicts())}
		}
	}
	return nil
}
