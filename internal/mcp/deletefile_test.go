package mcp

import (
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

// delete_file (design §5.3, D35, #103), through the fakes.

// fileOf returns the first episode of series 1 that has a file, as
// get_episodes shows it, skipping the first skip of them.
func fileOf(t *testing.T, cs *sdk.ClientSession, extra map[string]any, skip int) (fileID, episodeID int) {
	t.Helper()
	args := map[string]any{"series_id": 1}
	for k, v := range extra {
		args[k] = v
	}
	eps := structured(t, call(t, cs, "get_episodes", args))["episodes"].([]any)
	for _, e := range eps {
		m := e.(map[string]any)
		f, ok := m["file"].(map[string]any)
		if !ok {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		return int(f["episode_file_id"].(float64)), int(m["episode_id"].(float64))
	}
	t.Fatal("no episode with a file")
	return 0, 0
}

func TestDeleteFileAsksThenDeletes(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	fid, eid := fileOf(t, cs, nil, 0)
	args := map[string]any{"episode_file_id": fid}
	prev := structured(t, call(t, cs, "delete_file", args))
	golden(t, "delete_file_preview", prev)
	q := prev["question"].(string)
	if prev["warning"] != "the file will be permanently deleted" || prev["recycle_bin"] != "not set" || prev["unmonitors"] != nil ||
		!strings.HasPrefix(q, `Are you sure you want to delete the file of "`) || !strings.Contains(q, "is deleted permanently.") ||
		strings.Contains(q, "stop monitoring") || prev["app"] != "sonarr" || len(prev["episodes"].([]any)) != 1 {
		t.Fatalf("preview: %v", prev)
	}
	if hasFile, _ := r.fake.EpisodeState(eid); len(r.fake.Writes()) != 0 || !hasFile {
		t.Fatal("preview deleted")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "delete_file", args))
	golden(t, "delete_file_confirm", done)
	if done["deleted"] != true || done["monitored"] != true || !strings.HasPrefix(done["note"].(string), "Still monitored") || done["question"] != nil {
		t.Fatalf("confirm: %v", done)
	}
	w := r.fake.Writes()
	if len(w) != 1 || w[0].Method != "DELETE" || !strings.HasSuffix(w[0].Path, "/episodefile/"+strconv.Itoa(fid)) {
		t.Fatalf("writes: %+v", w)
	}
	if hasFile, mon := r.fake.EpisodeState(eid); hasFile || !mon || !r.fake.HasSeries(1) {
		t.Fatalf("after: file %v monitored %v", hasFile, mon)
	}
	if l := logs.String(); !strings.Contains(l, "delete_file start") || !strings.Contains(l, "level=WARN") || !strings.Contains(l, "outcome=deleted") {
		t.Fatalf("logs: %s", l)
	}
	// The file is gone: a second delete finds nothing and writes nothing.
	wantCode(t, call(t, cs, "delete_file", args), CodeNotFound)
	if len(r.fake.Writes()) != 1 {
		t.Fatal("a second delete was sent")
	}
}

// With a recycle bin and "Unmonitor Deleted Episodes" on, the question says
// both, and the answer reports what Sonarr did to the episode.
func TestDeleteFileSaysWhatSonarrWillDo(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	r.fake.SetMediaManagement("/recycle", true)
	fid, eid := fileOf(t, cs, nil, 1)
	prev := structured(t, call(t, cs, "delete_file", map[string]any{"episode_file_id": fid}))
	q := prev["question"].(string)
	if prev["recycle_bin"] != "set" || prev["warning"] != nil || prev["unmonitors"] != true ||
		!strings.Contains(q, "goes to the recycle bin.") || !strings.Contains(q, `"Unmonitor Deleted Episodes" setting is on`) {
		t.Fatalf("preview: %v", prev)
	}
	done := structured(t, call(t, cs, "delete_file", map[string]any{"episode_file_id": fid, "confirm": true}))
	ep := done["episodes"].([]any)[0].(map[string]any)
	if done["monitored"] != false || ep["monitored"] != false || !strings.Contains(done["note"].(string), "set_monitored") {
		t.Fatalf("confirm: %v", done)
	}
	if hasFile, mon := r.fake.EpisodeState(eid); hasFile || mon {
		t.Fatalf("after: file %v monitored %v", hasFile, mon)
	}
}

func TestDeleteFileRefusals(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	fid, eid := fileOf(t, cs, nil, 0)
	wantCode(t, call(t, cs, "delete_file", map[string]any{"episode_file_id": 0, "confirm": true}), CodeInvalidInput)
	wantCode(t, call(t, cs, "delete_file", map[string]any{"episode_file_id": 987654, "confirm": true}), CodeNotFound)
	// The delete scope, for the preview too.
	for _, scopes := range []string{"sonarr:read", "sonarr:read sonarr:write"} {
		no := r.sessionWith(t, r.auth.tokenScope(t, "nodelete", resource, time.Hour, scopes))
		wantCode(t, call(t, no, "delete_file", map[string]any{"episode_file_id": fid}), CodeInsufficientScope)
		wantCode(t, call(t, no, "delete_file", map[string]any{"episode_file_id": fid, "confirm": true}), CodeInsufficientScope)
	}
	// Sonarr down: an error, not a guess.
	r.fake.SetDown(true)
	wantCode(t, call(t, cs, "delete_file", map[string]any{"episode_file_id": fid, "confirm": true}), CodeSonarrError)
	r.fake.SetDown(false)
	if hasFile, _ := r.fake.EpisodeState(eid); len(r.fake.Writes()) != 0 || !hasFile {
		t.Fatalf("a refused call wrote: %+v", r.fake.Writes())
	}
}

// delete_file exists only when deleting is on.
func TestDeleteFileNeedsDeleteOn(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.Delete = false })
	res, err := r.session(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name == "delete_file" || tl.Name == "delete_series" {
			t.Fatalf("%s is offered with deleting off", tl.Name)
		}
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools listed")
	}
}

func TestRadarrDeleteFile(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	args := rargs(map[string]any{"movie_id": 1})
	prev := structured(t, call(t, cs, "delete_file", args))
	golden(t, "radarr_w_delete_file_preview", prev)
	q := prev["question"].(string)
	if prev["warning"] != "the file will be permanently deleted" || prev["unmonitors"] != nil || prev["app"] != "radarr" ||
		!strings.HasPrefix(q, `Are you sure you want to delete the file of "The Lighthouse Letters" (2019) from Radarr? The movie stays in the library.`) {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	args["confirm"] = true
	done := structured(t, call(t, cs, "delete_file", args))
	golden(t, "radarr_w_delete_file_confirm", done)
	onlyWrite(t, f, "DELETE", "/moviefile/11")
	if mon, _, _, ok := f.MovieState(1); !ok || !mon || done["monitored"] != true || done["deleted"] != true {
		t.Fatalf("after: %v", done)
	}
	if l := logs.String(); !strings.Contains(l, "delete_file start") || !strings.Contains(l, "app=radarr") {
		t.Fatalf("logs: %s", l)
	}
	// The movie is still there, without a file.
	if m := structured(t, call(t, cs, "get_movie", map[string]any{"movie_id": 1})); m["has_file"] != false {
		t.Fatalf("movie: %v", m)
	}
	wantCode(t, call(t, cs, "delete_file", args), CodeNothingToChange)
	wantCode(t, call(t, cs, "delete_file", rargs(map[string]any{"movie_id": 2})), CodeNothingToChange)

	// A recycle bin and "Unmonitor Deleted Movies".
	f.Set(func(x *fake.Radarr) { x.RecycleBin, x.AutoUnmonitor = "/recycle", true })
	prev = structured(t, call(t, cs, "delete_file", rargs(map[string]any{"movie_id": 3})))
	if q := prev["question"].(string); prev["recycle_bin"] != "set" || prev["warning"] != nil || prev["unmonitors"] != true ||
		!strings.Contains(q, "goes to the recycle bin.") || !strings.Contains(q, `"Unmonitor Deleted Movies" setting is on`) {
		t.Fatalf("preview: %v", prev)
	}
	done = structured(t, call(t, cs, "delete_file", rargs(map[string]any{"movie_id": 3, "confirm": true})))
	if mon, _, _, _ := f.MovieState(3); mon || done["monitored"] != false || !strings.Contains(done["note"].(string), "set_monitored") {
		t.Fatalf("confirm: %v", done)
	}
}

func TestRadarrDeleteFileRefusals(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	fid, _ := fileOf(t, cs, map[string]any{}, 0)
	// With two apps the app is required, and an id of the other app is refused.
	wantCode(t, call(t, cs, "delete_file", map[string]any{"movie_id": 1}), CodeInvalidInput)
	wantCode(t, call(t, cs, "delete_file", rargs(map[string]any{"episode_file_id": fid})), CodeInvalidInput)
	wantCode(t, call(t, cs, "delete_file", map[string]any{"app": "sonarr", "movie_id": 1}), CodeInvalidInput)
	wantCode(t, call(t, cs, "delete_file", rargs(map[string]any{"movie_id": 0})), CodeInvalidInput)
	wantCode(t, call(t, cs, "delete_file", rargs(map[string]any{"movie_id": 987654})), CodeNotFound)
	// One app's delete scope does not delete in the other.
	no := r.sessionWith(t, r.auth.tokenScope(t, "sonarrdelete", resource, time.Hour, "sonarr:read sonarr:write sonarr:delete radarr:read radarr:write offline_access"))
	wantCode(t, call(t, no, "delete_file", rargs(map[string]any{"movie_id": 1})), CodeInsufficientScope)
	wantCode(t, call(t, no, "delete_file", rargs(map[string]any{"movie_id": 1, "confirm": true})), CodeInsufficientScope)
	no = r.sessionWith(t, r.auth.tokenScope(t, "radarrdelete", resource, time.Hour, "sonarr:read sonarr:write radarr:read radarr:write radarr:delete offline_access"))
	wantCode(t, call(t, no, "delete_file", map[string]any{"app": "sonarr", "episode_file_id": fid, "confirm": true}), CodeInsufficientScope)
	noWrites(t, r, f)
}
