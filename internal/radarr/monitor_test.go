package radarr

import (
	"context"
	"net/http"
	"testing"
)

func TestSetMoviesMonitored(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if err := c.SetMoviesMonitored(ctx, []int{5, 7}, true); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodPut, "/movie/editor", "", `{"movieIds":[5,7],"monitored":true}`)
	for _, id := range []int{5, 7} {
		if mon, _, _, ok := f.MovieState(id); !ok || !mon {
			t.Errorf("movie %d not monitored", id)
		}
	}
	if err := c.SetMoviesMonitored(ctx, []int{5}, false); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 1, http.MethodPut, "/movie/editor", "", `{"movieIds":[5],"monitored":false}`)
	if mon, prof, avail, _ := f.MovieState(5); mon || prof != 1 || avail != "tba" {
		t.Fatalf("other fields changed: %v %d %s", mon, prof, avail)
	}
	// The list read after a write is fresh: the cache was emptied.
	all, err := c.AllMovies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.ID == 7 && !m.Monitored {
			t.Error("stale movie list after a write")
		}
	}
	if c.SetMoviesMonitored(ctx, nil, true) == nil {
		t.Fatal("no ids accepted")
	}
}

func TestEditMovieSendsOnlyWhatIsGiven(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	two := 2
	if err := c.EditMovie(ctx, 1, MovieEdit{QualityProfileID: &two}); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodPut, "/movie/editor", "", `{"movieIds":[1],"qualityProfileId":2}`)
	if mon, prof, avail, _ := f.MovieState(1); !mon || prof != 2 || avail != "released" {
		t.Fatalf("state %v %d %s", mon, prof, avail)
	}
	if err := c.EditMovie(ctx, 1, MovieEdit{MinimumAvailability: "inCinemas"}); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 1, http.MethodPut, "/movie/editor", "", `{"movieIds":[1],"minimumAvailability":"inCinemas"}`)
	if _, prof, avail, _ := f.MovieState(1); prof != 2 || avail != "inCinemas" {
		t.Fatalf("state %d %s", prof, avail)
	}
	if err := c.EditMovie(ctx, 2, MovieEdit{QualityProfileID: &two, MinimumAvailability: "tba"}); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 2, http.MethodPut, "/movie/editor", "", `{"movieIds":[2],"qualityProfileId":2,"minimumAvailability":"tba"}`)

	// Radarr's own validation of an enum and of a profile: nothing changes.
	if err := c.EditMovie(ctx, 3, MovieEdit{MinimumAvailability: "soon"}); KindOf(err) != KindRejected {
		t.Fatalf("bad enum: %v", err)
	}
	nine := 99
	if err := c.EditMovie(ctx, 3, MovieEdit{QualityProfileID: &nine}); KindOf(err) != KindRejected {
		t.Fatalf("bad profile: %v", err)
	}
	if _, prof, avail, _ := f.MovieState(3); prof != 2 || avail != "inCinemas" {
		t.Fatalf("a refused edit changed the movie: %d %s", prof, avail)
	}
	n := len(f.Writes())
	zero := 0
	if c.EditMovie(ctx, 3, MovieEdit{}) == nil || c.EditMovie(ctx, 0, MovieEdit{MinimumAvailability: "tba"}) == nil || c.EditMovie(ctx, 3, MovieEdit{QualityProfileID: &zero}) == nil {
		t.Fatal("an empty or invalid edit was accepted")
	}
	if len(f.Writes()) != n {
		t.Fatal("a local refusal sent a request")
	}
}

func TestCollectionMonitoredAndPreview(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	p, err := c.CollectionByID(ctx, 2)
	if err != nil || p.Title != "Paper Moons Saga" || p.Monitored || p.MovieCount != 3 || p.InLibrary != 1 || len(p.Missing) != 2 ||
		p.Missing[0] != (MissingMovie{TmdbID: 800091, Title: "Paper Moons: Origins", Year: 2021}) {
		t.Fatalf("%+v %v", p, err)
	}
	noLeak(t, "collection preview", p)
	if _, err := c.CollectionByID(ctx, 99); KindOf(err) != KindNotFound {
		t.Fatalf("unknown: %v", err)
	}
	if err := c.SetCollectionMonitored(ctx, 2, true); err != nil {
		t.Fatal(err)
	}
	// Exactly the bulk body: no monitorMovies, no movie ids.
	wantWrite(t, f, 0, http.MethodPut, "/collection", "", `{"collectionIds":[2],"monitored":true}`)
	if !f.CollectionMonitored(2) {
		t.Fatal("collection not monitored")
	}
	// The preview after the write is fresh (the write emptied the cache), and no movie changed.
	if p, err := c.CollectionByID(ctx, 2); err != nil || !p.Monitored {
		t.Fatalf("after: %+v %v", p, err)
	}
	if mon, _, _, _ := f.MovieState(3); !mon {
		t.Fatal("a movie of the collection changed")
	}
	if c.SetCollectionMonitored(ctx, 0, true) == nil {
		t.Fatal("id 0 accepted")
	}
}

func TestRenamePreviewAndRenameFiles(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	items, err := c.RenamePreview(ctx, 3)
	if err != nil || len(items) != 1 || items[0].MovieFileID != 13 || items[0].MovieID != 3 || items[0].ExistingPath == items[0].NewPath {
		t.Fatalf("%+v %v", items, err)
	}
	if got := f.QueriesSeen(); got[len(got)-1] != "GET /api/v3/rename?movieId=3" {
		t.Fatalf("query %v", got)
	}
	if none, err := c.RenamePreview(ctx, 1); err != nil || len(none) != 0 {
		t.Fatalf("movie with nothing to rename: %+v %v", none, err)
	}
	if len(f.Writes()) != 0 {
		t.Fatal("the preview wrote")
	}
	cmd, err := c.PostCommand(ctx, map[string]any{"name": "RenameFiles", "movieId": 3, "files": []int{13}})
	if err != nil || cmd.Name != "RenameFiles" {
		t.Fatalf("%+v %v", cmd, err)
	}
	wantWrite(t, f, 0, http.MethodPost, "/command", "", `{"name":"RenameFiles","movieId":3,"files":[13]}`)
	if f.PendingRenames(3) != 0 || f.PendingRenames(9) != 1 {
		t.Fatalf("pending %d %d", f.PendingRenames(3), f.PendingRenames(9))
	}
	if after, _ := c.RenamePreview(ctx, 3); len(after) != 0 {
		t.Fatalf("still listed: %+v", after)
	}
	if _, err := c.RenamePreview(ctx, 0); err == nil {
		t.Fatal("id 0 accepted")
	}
}

// The only PUTs are the editor and the bulk collection route: never a
// full-replace PUT of a movie or a collection.
func TestNoFullReplacePuts(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	two := 2
	_ = c.SetMoviesMonitored(ctx, []int{1}, false)
	_ = c.EditMovie(ctx, 1, MovieEdit{QualityProfileID: &two})
	_ = c.SetCollectionMonitored(ctx, 1, false)
	puts := 0
	for _, w := range f.Writes() {
		if w.Method != http.MethodPut {
			continue
		}
		puts++
		if w.Path != "/api/v3/movie/editor" && w.Path != "/api/v3/collection" {
			t.Errorf("PUT %s", w.Path)
		}
	}
	if puts != 3 {
		t.Fatalf("%d PUTs", puts)
	}
}
