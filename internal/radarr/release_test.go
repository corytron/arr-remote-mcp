package radarr

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

func TestSearchReleasesForMovie(t *testing.T) {
	f, c := newFake(t)
	rels, err := c.SearchReleasesForMovie(context.Background(), 1)
	if err != nil || len(rels) != 3 {
		t.Fatalf("%+v %v", rels, err)
	}
	if got := f.QueriesSeen(); got[len(got)-1] != "GET /api/v3/release?movieId=1" {
		t.Fatalf("query %v", got)
	}
	a, tor, rej := rels[0], rels[1], rels[2]
	if a.GUID != fake.RadarrGUIDApproved || a.IndexerID != 1 || a.Indexer != "Indexer One" || !a.Approved || a.Protocol != "usenet" || a.Seeders != nil ||
		a.Size != 2147483648 || a.Quality.Quality.Name != "WEBDL-1080p" || len(a.Languages) != 1 || a.CustomFormatScore != 10 || a.ReleaseGroup != "GRP" ||
		!strings.HasPrefix(a.Title, "The.Lighthouse.Letters.2019.") {
		t.Fatalf("approved %+v", a)
	}
	if tor.Seeders == nil || *tor.Seeders != 42 || *tor.Leechers != 3 || tor.Edition != "Extended" || tor.Protocol != "torrent" {
		t.Fatalf("torrent %+v", tor)
	}
	if rej.Approved || len(rej.Rejections) != 2 || rej.Rejections[0] != "Quality HDTV-720p is not wanted in profile" {
		t.Fatalf("rejected %+v", rej)
	}
	noLeak(t, "releases", rels)
	// The type has no field that could hold a link, magnet or hash.
	rt := reflect.TypeOf(Release{})
	for i := 0; i < rt.NumField(); i++ {
		n := strings.ToLower(rt.Field(i).Name)
		for _, bad := range []string{"url", "magnet", "hash", "comment"} {
			if strings.Contains(n, bad) {
				t.Errorf("Release has a %s field", rt.Field(i).Name)
			}
		}
	}
	if _, err := c.SearchReleasesForMovie(context.Background(), 0); err == nil {
		t.Fatal("id 0 accepted")
	}
	if _, err := c.SearchReleasesForMovie(context.Background(), 4040); KindOf(err) != KindBadResponse {
		t.Fatalf("unknown movie: %v", err)
	}
}

func TestGrabRelease(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if _, err := c.SearchReleasesForMovie(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if err := c.GrabRelease(ctx, fake.RadarrGUIDTorrent, 2); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodPost, "/release", "", `{"guid":"`+fake.RadarrGUIDTorrent+`","indexerId":2}`)
	// A guid under the wrong indexer was never handed out.
	if err := c.GrabRelease(ctx, fake.RadarrGUIDTorrent, 1); KindOf(err) != KindNotFound {
		t.Fatalf("wrong indexer: %v", err)
	}
	// After the search cache expires every grab is a 404.
	f.ExpireReleases()
	if err := c.GrabRelease(ctx, fake.RadarrGUIDApproved, 1); KindOf(err) != KindNotFound {
		t.Fatalf("expired: %v", err)
	}
	for _, bad := range []struct {
		g string
		i int
	}{{"", 1}, {"g", 0}} {
		if err := c.GrabRelease(ctx, bad.g, bad.i); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if len(f.Writes()) != 3 {
		t.Fatalf("writes %+v", f.Writes())
	}
}
