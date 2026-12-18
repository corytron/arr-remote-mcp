package radarr

import (
	"reflect"
	"strings"
	"testing"
)

// TestTypesHaveNoLinksSettingsOrMaps walks every type the client returns. No
// type may declare a field for a download, info, magnet, guid, indexer or
// image link, a trailer, a provider's `fields` or a secret, and none may
// hold a map or an `any` (claude.ai drops a tool whose schema has a map).
func TestTypesHaveNoLinksSettingsOrMaps(t *testing.T) {
	forbidden := map[string]bool{
		"downloadurl": true, "magneturl": true, "magnet": true, "guid": true, "infourl": true, "nzbinfourl": true, "commenturl": true,
		"url": true, "remoteurl": true, "fields": true, "baseurl": true, "apikey": true, "password": true, "images": true,
		"youtubetrailerid": true, "website": true, "indexerid": true, "torrentinfohash": true,
	}
	allowed := map[string]bool{"Health.wikiUrl": true} // the Servarr wiki page of a check
	roots := []any{
		Movie{}, MovieSummary{}, Collection{}, QualityProfile{}, QualityDefinition{}, RootFolder{}, DiskSpace{}, Health{}, Provider{},
		QueuePage{}, QueueStatus{}, ImportCandidate{}, Command{}, WantedPage{}, HistoryPage{}, BlocklistPage{}, ParseResult{}, SystemStatus{},
	}
	seen := map[reflect.Type]bool{}
	var walk func(path string, ty reflect.Type)
	walk = func(path string, ty reflect.Type) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Array {
			ty = ty.Elem()
		}
		switch ty.Kind() {
		case reflect.Map:
			t.Errorf("%s: a map", path)
			return
		case reflect.Interface:
			t.Errorf("%s: an interface", path)
			return
		case reflect.Struct:
		default:
			return
		}
		if seen[ty] {
			return
		}
		seen[ty] = true
		for i := range ty.NumField() {
			f := ty.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if f.Anonymous && name == "" {
				walk(path+"."+f.Name, f.Type)
				continue
			}
			if forbidden[strings.ToLower(name)] || forbidden[strings.ToLower(f.Name)] {
				t.Errorf("%s.%s (json %q) is a link, setting or secret", ty.Name(), f.Name, name)
			}
			if strings.HasSuffix(strings.ToLower(f.Name), "url") && !allowed[ty.Name()+"."+name] {
				t.Errorf("%s.%s looks like a link", ty.Name(), f.Name)
			}
			walk(path+"."+f.Name, f.Type)
		}
	}
	for _, r := range roots {
		walk(reflect.TypeOf(r).Name(), reflect.TypeOf(r))
	}
}

// The history `data` object is read through a fixed list of keys.
func TestHistoryDataAllowlist(t *testing.T) {
	var d HistoryData
	body := `{"indexer":"A","downloadUrl":"https://x.example.net/k","guid":"g","size":1234,"customFormatScore":"5","message":null,"importedPath":"/movies/x","droppedPath":3.5,"reason":true}`
	if err := d.UnmarshalJSON([]byte(body)); err != nil {
		t.Fatal(err)
	}
	want := HistoryData{Indexer: "A", Size: "1234", CustomFormatScore: "5", ImportedPath: "/movies/x", DroppedPath: "3.5", Reason: "true"}
	if d != want {
		t.Fatalf("got %+v", d)
	}
	for _, in := range []string{`null`, `"text"`, `[1]`, `7`} {
		d = HistoryData{Indexer: "stale"}
		if err := d.UnmarshalJSON([]byte(in)); err != nil || d != (HistoryData{}) {
			t.Fatalf("%s: %+v %v", in, d, err)
		}
	}
}
