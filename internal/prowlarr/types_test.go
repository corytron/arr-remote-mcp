package prowlarr

import (
	"reflect"
	"strings"
	"testing"
)

// TestTypesHaveNoLinksSettingsOrMaps walks every type the client returns. No
// type may declare a field for a download, info, magnet, guid, comment,
// indexer or app link, a provider's `fields`, a host or a secret, and none
// may hold a map or an `any` (claude.ai drops a tool whose schema has a map).
func TestTypesHaveNoLinksSettingsOrMaps(t *testing.T) {
	forbidden := map[string]bool{
		"downloadurl": true, "magneturl": true, "magnet": true, "guid": true, "infourl": true, "commenturl": true, "url": true,
		"fields": true, "baseurl": true, "prowlarrurl": true, "indexerurls": true, "legacyurls": true, "apikey": true, "password": true,
		"cookie": true, "passkey": true, "token": true, "host": true, "hosts": true, "infohash": true, "definitionname": true,
		"filename": true, "infolink": true,
	}
	allowed := map[string]bool{"Health.wikiUrl": true} // the Servarr wiki page of a check
	roots := []any{
		Health{}, Indexer{}, IndexerDetail{}, IndexerCounts{}, IndexerStats{}, IndexerApp{}, Overview{}, HistoryPage{}, Command{},
		Release{}, SystemStatus{},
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
				t.Errorf("%s.%s (json %q) is a link, setting, host or secret", ty.Name(), f.Name, name)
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
	body := `{"query":"Show Alpha","url":"https://x.example.net/k","host":"192.0.2.1","queryResults":12,"elapsedTime":"400","cached":false,"source":"Sonarr","grabTitle":null,"categories":"5030,5040","queryType":true,"limit":"100"}`
	if err := d.UnmarshalJSON([]byte(body)); err != nil {
		t.Fatal(err)
	}
	want := HistoryData{Query: "Show Alpha", QueryResults: "12", ElapsedTime: "400", Source: "Sonarr", Categories: "5030,5040", QueryType: "true"}
	if d != want {
		t.Fatalf("got %+v", d)
	}
	for _, in := range []string{`null`, `"text"`, `[1]`, `7`} {
		d = HistoryData{Query: "stale"}
		if err := d.UnmarshalJSON([]byte(in)); err != nil || d != (HistoryData{}) {
			t.Fatalf("%s: %+v %v", in, d, err)
		}
	}
}
