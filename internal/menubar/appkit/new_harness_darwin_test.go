package appkit

import (
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
)

type fourth struct{ owntest.Plugin }

func (fourth) Display() harness.Display {
	return harness.Display{Name: "Fourth Agent", Logo: harness.Logo{Fill: "#123456", D: "M2 2h20v20z"}}
}

// The island draws the mark of any plugin, and the initial of a harness that no
// plugin names.
func TestIslandDrawsANewHarness(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	reg, err := harness.NewRegistry(fourth{})
	if err != nil {
		t.Fatal(err)
	}
	n := &native{plugins: reg}
	if n.artOf(owntest.Name) != owntest.Name || n.logoImage(owntest.Name, "", "#ffffff") == 0 {
		t.Error("the plugin's mark is not drawn")
	}
	if n.artOf("stranger") != artInitial+"s" || n.logoImage("stranger", "", "#ffffff") != 0 {
		t.Error("a harness without a plugin does not have its initial")
	}
}
