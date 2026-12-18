package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolListBudget is the most bytes the tool list's descriptions plus input
// schemas may take with every tool on (design §5.1 and §8, D19): the model
// carries them through every turn of every chat.
const ToolListBudget = 24 << 10

func TestToolListBudget(t *testing.T) {
	cs := newRig(t, func(o *Options) { o.Writes, o.Delete = true, true }).session(t)
	total := measureToolList(t, cs)
	t.Logf("%d bytes of %d", total, ToolListBudget)
	if total > ToolListBudget {
		t.Errorf("tool list descriptions plus input schemas are %d bytes, over the %d budget: shorten a description", total, ToolListBudget)
	}
}

// TwoAppToolListBudget is the same limit with Sonarr and Radarr on and
// writes and delete enabled (multi-app.md §5, §7): the measured size, rounded
// up to the next 512 bytes.
const TwoAppToolListBudget = 33 << 10

func TestTwoAppToolListBudget(t *testing.T) {
	r, _ := twoApps(t)
	total := measureToolList(t, r.session(t))
	t.Logf("%d bytes of %d", total, TwoAppToolListBudget)
	if total > TwoAppToolListBudget {
		t.Errorf("two-app tool list descriptions plus input schemas are %d bytes, over the %d budget: shorten a description", total, TwoAppToolListBudget)
	}
}

// AllAppsToolListBudget is the limit with Sonarr, Radarr and Bazarr on and
// writes and delete enabled (multi-app.md §5.5).
const AllAppsToolListBudget = 48 << 10

var bazarrToolNames = []string{"list_wanted_subtitles", "get_subtitles", "get_subtitle_history", "list_subtitle_profiles", "list_subtitle_jobs",
	"download_subtitles", "search_missing_subtitles", "set_subtitle_profile"}

func TestAllAppsToolListBudget(t *testing.T) {
	r, _, _ := threeApps(t)
	cs := r.session(t)
	total := measureToolList(t, cs)
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	bz := 0
	for _, tl := range res.Tools {
		if slices.Contains(bazarrToolNames, tl.Name) {
			in, _ := json.Marshal(tl.InputSchema)
			t.Logf("bazarr %-24s %d bytes", tl.Name, len(tl.Description)+len(in))
			bz += len(tl.Description) + len(in)
			if len(tl.Description) >= 330 {
				t.Errorf("%s: description is %d characters, over 330", tl.Name, len(tl.Description))
			}
			if !strings.HasSuffix(tl.Description, untrustedBazarr) {
				t.Errorf("%s: description does not end with the Bazarr warning", tl.Name)
			}
		}
	}
	t.Logf("%d bytes of %d; Bazarr's eight tools add %d bytes", total, AllAppsToolListBudget, bz)
	if total > AllAppsToolListBudget {
		t.Errorf("all-apps tool list descriptions plus input schemas are %d bytes, over the %d budget: shorten a description", total, AllAppsToolListBudget)
	}
}

// measureToolList logs each tool's description and input schema bytes,
// largest first, and returns their sum.
func measureToolList(t *testing.T, cs *sdk.ClientSession) int {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name     string
		desc, in int
	}
	var rows []row
	total := 0
	for _, tl := range res.Tools {
		in, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row{tl.Name, len(tl.Description), len(in)})
		total += len(tl.Description) + len(in)
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].desc+rows[a].in > rows[b].desc+rows[b].in })
	for _, r := range rows {
		t.Logf("%-24s description %4d  input schema %4d", r.name, r.desc, r.in)
	}
	t.Logf("%d tools", len(rows))
	return total
}

// claude.ai leaves a tool out of the model's list when its input or output
// schema has a map, an object with a schema (or true) for
// additionalProperties (design §5.1, #53). A list of {key, value} objects
// says the same and is kept.
func TestNoMapSchemas(t *testing.T) {
	two, _ := twoApps(t)
	three, _, _ := threeApps(t)
	bazarrAlone, _ := bazarrOnly(t)
	radarrAlone, _ := radarrOnly(t)
	for name, cs := range map[string]*sdk.ClientSession{
		"sonarr":     newRig(t, func(o *Options) { o.Writes, o.Delete = true, true }).session(t),
		"two apps":   two.session(t),
		"three apps": three.session(t),
		"bazarr":     bazarrAlone.session(t),
		"radarr":     radarrAlone.session(t),
	} {
		t.Run(name, func(t *testing.T) { noMapSchemas(t, cs) })
	}
}

func noMapSchemas(t *testing.T, cs *sdk.ClientSession) {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch n := v.(type) {
		case map[string]any:
			if ap, ok := n["additionalProperties"]; ok {
				if b, isBool := ap.(bool); !isBool || b {
					t.Errorf("%s has a map (additionalProperties %v)", path, ap)
				}
			}
			for k, c := range n {
				walk(path+"/"+k, c)
			}
		case []any:
			for i, c := range n {
				walk(fmt.Sprintf("%s[%d]", path, i), c)
			}
		}
	}
	for _, tl := range res.Tools {
		for name, s := range map[string]any{"input": tl.InputSchema, "output": tl.OutputSchema} {
			b, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			var v any
			if err := json.Unmarshal(b, &v); err != nil {
				t.Fatal(err)
			}
			walk(tl.Name+"."+name, v)
		}
	}
}
