package bazarr

import (
	"reflect"
	"strings"
	"testing"
)

// TestTypesHaveNoLinksSettingsOrMaps walks every type the client returns. No
// type may declare a field for an image, a video path, a download link, a
// provider's settings or a secret, and none may hold a map or an `any`
// (claude.ai drops a tool whose schema has a map).
func TestTypesHaveNoLinksSettingsOrMaps(t *testing.T) {
	forbidden := map[string]bool{
		"poster": true, "fanart": true, "images": true, "url": true, "downloadurl": true, "magnet": true, "fields": true, "apikey": true,
		"password": true, "token": true, "cookie": true, "path": true, "overview": true, "scenename": true, "directory": true,
		"bazarrdirectory": true, "subtitle": true, "subsid": true, "uploader": true,
	}
	roots := []any{
		Status{}, Badges{}, HealthIssue{}, Provider{}, Language{}, Profile{}, SeriesInfo{}, EpisodeSubtitles{}, MovieSubtitles{},
		WantedEpisodePage{}, WantedMoviePage{}, HistoryPage{}, JobList{}, []JobCount{},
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
		if seen[ty] || ty.PkgPath() == "time" {
			return
		}
		seen[ty] = true
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			name := strings.ToLower(strings.Split(f.Tag.Get("json"), ",")[0])
			if ty.Name() == "Subtitle" && name == "path" { // a subtitle file path is kept (the MCP layer decides)
				continue
			}
			if forbidden[name] || forbidden[strings.ToLower(f.Name)] {
				t.Errorf("%s.%s: a forbidden field", path, f.Name)
			}
			walk(path+"."+f.Name, f.Type)
		}
	}
	for _, r := range roots {
		walk(reflect.TypeOf(r).String(), reflect.TypeOf(r))
	}
}

func TestActionNames(t *testing.T) {
	want := map[int]string{0: "deleted", 1: "downloaded", 2: "manual", 3: "upgraded", 4: "uploaded", 5: "synced", 6: "translated", 7: "extracted", 9: "unknown (9)"}
	for n, s := range want {
		if ActionName(n) != s {
			t.Errorf("%d: %q", n, ActionName(n))
		}
	}
}
