package mcp

import (
	"context"
	"testing"
)

// allApps is a rig with every app this build can serve, writes and delete on.
func allApps(t *testing.T) *rig {
	t.Helper()
	_, addR := withRadarr(t)
	_, addB := withBazarr(t)
	_, addP := withProfilarr(t)
	_, addW := withProwlarr(t)
	return newRig(t, func(o *Options) {
		addR(o)
		addB(o)
		addP(o)
		addW(o)
		o.Writes, o.Delete = true, true
	})
}

// With every app configured: each registered tool names its apps (the scope
// guard refuses one that does not), no schema has a map (#53), and the list
// is pinned. TestAllAppsToolListBudget holds its size.
func TestAllApps(t *testing.T) {
	cs := allApps(t).session(t)
	for _, name := range toolNames(t, cs) {
		if name != "get_overview" && len(toolApps[name]) == 0 {
			t.Errorf("%s is registered but not in toolApps", name)
		}
	}
	noMapSchemas(t, cs)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_all_apps", res.Tools)
	// Every configured app has its own section in the overview.
	m := structured(t, call(t, cs, "get_overview", nil))
	for _, app := range knownApps {
		if _, ok := m[string(app)]; !ok {
			t.Errorf("get_overview has no %s section", app)
		}
	}
}
