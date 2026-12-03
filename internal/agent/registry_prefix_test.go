package agent

import (
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/mcp"
)

func TestRegistryDeregisterPrefixRemovesOnlyThatServer(t *testing.T) {
	reg := NewRegistry()
	for _, td := range []struct{ server, tool string }{
		{"gh", "list_issues"}, {"gh", "get_me"}, {"gh2", "list_issues"}, {"other", "x"},
	} {
		reg.Register(NewMCPTool(td.server, mcp.ToolDescriptor{Name: td.tool}, nil, "ask", false, 0))
	}
	// A native tool must never be touched.
	reg.Register(NewMCPTool("native", mcp.ToolDescriptor{Name: "read_file"}, nil, "ask", false, 0))

	removed := reg.DeregisterPrefix("mcp/gh/")
	if strings.Join(removed, ",") != "mcp/gh/get_me,mcp/gh/list_issues" {
		t.Fatalf("removed = %v", removed)
	}
	for _, keep := range []string{"mcp/gh2/list_issues", "mcp/other/x", "mcp/native/read_file"} {
		if _, ok := reg.Get(keep); !ok {
			t.Errorf("%s must survive removal of the gh server (prefix includes the trailing slash)", keep)
		}
	}
	if got := reg.DeregisterPrefix("mcp/gh/"); len(got) != 0 {
		t.Errorf("second removal should be a no-op, got %v", got)
	}
}
