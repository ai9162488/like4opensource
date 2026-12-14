package l4l

import (
	"os"
	"regexp"
	"testing"
)

// The installer carries the tool generation in its version info so the
// release page can read it from the uploaded file; it must match ToolAPI.
func TestInstallerToolApiMatches(t *testing.T) {
	b, err := os.ReadFile("../../build/windows/installer/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^VIAddVersionKey\s+"ToolApi"\s+"([^"]*)"`).FindSubmatch(b)
	if m == nil {
		t.Fatal(`project.nsi has no VIAddVersionKey "ToolApi"`)
	}
	if string(m[1]) != ToolAPI {
		t.Fatalf("project.nsi ToolApi = %q, l4l.ToolAPI = %q", m[1], ToolAPI)
	}
}
