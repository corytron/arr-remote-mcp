package mcp

import (
	"encoding/json"
	"sort"
	"testing"
)

// ToolListBudget is the most bytes the tool list's descriptions plus input
// schemas may take with every tool on (design §5.1 and §8, D19): the model
// carries them through every turn of every chat.
const ToolListBudget = 22 << 10

func TestToolListBudget(t *testing.T) {
	cs := newRig(t, func(o *Options) { o.Writes, o.Delete = true, true }).session(t)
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
	t.Logf("%d tools, %d bytes of %d", len(rows), total, ToolListBudget)
	if total > ToolListBudget {
		t.Errorf("tool list descriptions plus input schemas are %d bytes, over the %d budget: shorten a description", total, ToolListBudget)
	}
}
