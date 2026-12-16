package mcp

import (
	"encoding/json"
	"fmt"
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

// claude.ai leaves a tool out of the model's list when its input or output
// schema has a map, an object with a schema (or true) for
// additionalProperties (design §5.1, #53). A list of {key, value} objects
// says the same and is kept.
func TestNoMapSchemas(t *testing.T) {
	cs := newRig(t, func(o *Options) { o.Writes, o.Delete = true, true }).session(t)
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
