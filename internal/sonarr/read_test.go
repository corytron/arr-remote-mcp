package sonarr

import (
	"context"
	"testing"

	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

func TestReadEndpointsDecode(t *testing.T) {
	f := fake.New()
	defer f.Close()
	c := newClient(t, f.URL, fake.Key)
	ctx := context.Background()

	all, err := c.AllSeries(ctx)
	if err != nil || len(all) != 3 || all[0].Statistics == nil || len(all[0].Seasons) != 3 || all[0].Seasons[2].Statistics.EpisodeFileCount != 3 {
		t.Fatalf("series: %v %+v", err, all)
	}
	if one, err := c.SeriesByID(ctx, 2); err != nil || one.Title != "Lanterns of Vell" || one.Status != "ended" {
		t.Fatalf("series 2: %v %+v", err, one)
	}
	if _, err := c.SeriesByID(ctx, 99); KindOf(err) != KindNotFound {
		t.Fatalf("missing series: %v", err)
	}
	if l, err := c.LookupSeries(ctx, "tvdb:900010"); err != nil || len(l) != 1 || l[0].ID != 0 || l[0].Folder != "Moonwake Station" {
		t.Fatalf("lookup: %v %+v", err, l)
	}
	if eps, err := c.Episodes(ctx, 1, 2); err != nil || len(eps) != 8 || eps[0].SeasonNumber != 2 {
		t.Fatalf("episodes: %v %d", err, len(eps))
	}
	if p, err := c.QualityProfiles(ctx); err != nil || len(p) != 2 || len(p[0].Items[1].Items) != 2 {
		t.Fatalf("profiles: %v %+v", err, p)
	}
	if d, err := c.QualityDefinitions(ctx); err != nil || len(d) != 5 || d[3].MaxSize != nil {
		t.Fatalf("definitions: %v %+v", err, d)
	}
	if l, err := c.Languages(ctx); err != nil || len(l) != 5 {
		t.Fatalf("languages: %v", err)
	}
	if r, err := c.RootFolders(ctx); err != nil || len(r) != 1 || len(r[0].UnmappedFolders) != 1 {
		t.Fatalf("root folders: %v %+v", err, r)
	}
	if d, err := c.DiskSpace(ctx); err != nil || len(d) != 2 {
		t.Fatalf("disk space: %v", err)
	}
	if h, err := c.Health(ctx); err != nil || len(h) != 4 {
		t.Fatalf("health: %v", err)
	}
	for _, k := range []string{DownloadClients, Indexers, ImportLists, Notifications} {
		if _, err := c.Providers(ctx, k); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	if _, err := c.Providers(ctx, "system/backup"); err == nil {
		t.Fatal("unknown provider kind accepted")
	}
	q, err := c.Queue(ctx)
	if err != nil || q.TotalRecords != 7 || q.Records[1].Series == nil || q.Records[1].Episode == nil || q.Records[1].Episode.EpisodeNumber != 6 || q.Records[0].DownloadID != "" || q.Records[0].TrackedDownloadState != "" {
		t.Fatalf("queue: %v %+v", err, q)
	}
	cands, err := c.ImportCandidates(ctx, fake.DLPending, "")
	if err != nil || len(cands) != 2 || len(cands[1].Rejections) != 2 || cands[0].Series != nil {
		t.Fatalf("candidates: %v %+v", err, cands)
	}
	if _, err := c.ImportCandidates(ctx, "", ""); err == nil {
		t.Fatal("no key accepted")
	}
	if _, err := c.ImportCandidates(ctx, "a", "b"); err == nil {
		t.Fatal("both keys accepted")
	}
	if m, err := c.MediaManagementConfig(ctx); err != nil || m.RecycleBin != "" {
		t.Fatalf("media management: %v %+v", err, m)
	}
	if cmds, err := c.Commands(ctx); err != nil || len(cmds) != 0 {
		t.Fatalf("commands: %v", err)
	}
}
