package messages

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestRefusalKeepsKindAndTextThroughJSON(t *testing.T) {
	for _, kind := range []error{ErrForbidden, ErrConflict, ErrExists, ErrNotFound, ErrInvalid} {
		in := Refused(kind, `text with "quotes" & <more>`)
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out Refusal
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		if out.Error() != in.Error() || !errors.Is(&out, kind) {
			t.Errorf("%v came back as %v (%v)", kind, out.Error(), out.Kind)
		}
	}
	if Refused(ErrInvalid, "x").Error() != "x" {
		t.Error("the text is not exact")
	}
}
