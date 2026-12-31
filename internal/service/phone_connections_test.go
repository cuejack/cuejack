package service

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// The closed lists are the phone's: ConnectionRecordTests.theMacKnowsEveryValue
// reads the same file.
func TestPhoneConnectionValues(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/connection-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Reasons, Networks, Kinds, Outcomes, Ends []string
		Sample                                   PhoneConnection
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	v := phoneConnectionValues
	if !reflect.DeepEqual([][]string{f.Reasons, f.Networks, f.Kinds, f.Outcomes, f.Ends}, [][]string{v.Reasons, v.Networks, v.Kinds, v.Outcomes, v.Ends}) {
		t.Fatalf("the lists differ: %+v, the phone's %+v", v, f)
	}
	if !f.Sample.valid() {
		t.Fatal("the sample is refused")
	}
}
