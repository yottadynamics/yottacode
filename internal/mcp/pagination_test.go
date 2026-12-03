package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestHTTPClient_ListToolsFollowsPagination is the regression test for
// truncated catalogs: with a server page size of 1, every tool must still be
// discovered.
func TestHTTPClient_ListToolsFollowsPagination(t *testing.T) {
	srv := sdk.NewServer(&sdk.Implementation{Name: "paged", Version: "test"}, &sdk.ServerOptions{PageSize: 1})
	for _, name := range []string{"alpha", "beta", "gamma"} {
		sdk.AddTool(srv, &sdk.Tool{Name: name, Description: name}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{}, nil, nil
		})
	}
	ts := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, nil))
	t.Cleanup(ts.Close)

	c := NewHTTPClient("test", ts.URL, nil, false, Policy{}, "", nil)
	t.Cleanup(func() { _ = c.Stop(context.Background()) })
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	tools, err := c.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tools, want 3 across pages: %+v", len(tools), tools)
	}
}
