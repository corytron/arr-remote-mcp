package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
)

// Release 2 monitoring and rename endpoints, in the real shapes (research
// §9): PUT /series/editor, POST /seasonpass, PUT /episode/monitor answer 202;
// GET /rename lists {id, seriesId, seasonNumber, episodeNumbers,
// episodeFileId, existingPath, newPath}, both paths relative to the series
// folder ("Season 01/x.mkv"). Each write is applied to the
// fake's state, so a re-read shows it. PUT /series/{id} is deliberately not
// served.

// renameItem is a file that does not match the naming scheme.
type renameItem struct {
	SeriesID, Season, FileID int
	Numbers                  []int
	Existing, New            string
}

func newItems(x *series) string {
	if x.NewItems == "" {
		return "all"
	}
	return x.NewItems
}

func (s *Server) registerMonitor(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v3/series/editor", s.seriesEditor)
	mux.HandleFunc("POST /api/v3/seasonpass", s.seasonPass)
	mux.HandleFunc("PUT /api/v3/episode/monitor", s.episodeMonitor)
	mux.HandleFunc("GET /api/v3/rename", s.getRename)
	// Series 1 holds files named in an old scheme: three in season 1, two in season 2.
	for _, f := range []struct{ season, ep int }{{1, 1}, {1, 2}, {1, 3}, {2, 1}, {2, 2}} {
		s.renames = append(s.renames, renameItem{SeriesID: 1, Season: f.season, FileID: 7000 + f.season*100 + f.ep, Numbers: []int{f.ep},
			Existing: fmt.Sprintf("Season %02d/quiet.harbor.s%02de%02d.mkv", f.season, f.season, f.ep),
			New:      fmt.Sprintf("Season %02d/The Quiet Harbor - S%02dE%02d - Episode %d.mkv", f.season, f.season, f.ep, f.ep)})
	}
	// Season 2's second file moves to another season folder (a changed folder format).
	s.renames[4].Existing = "Season 2/quiet.harbor.s02e02.mkv"
}

// AddRenames adds n more files to rename in series 1, season 1 (to test the
// preview cap).
func (s *Server) AddRenames(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < n; i++ {
		s.renames = append(s.renames, renameItem{SeriesID: 1, Season: 1, FileID: 9000 + i, Numbers: []int{50 + i},
			Existing: fmt.Sprintf("Season 01/extra.%d.mkv", i),
			New:      fmt.Sprintf("Season 01/The Quiet Harbor - S01E%02d.mkv", 50+i)})
	}
}

// RequestLog is "METHOD /path" of every authorized request, in order.
func (s *Server) RequestLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

// EpisodeMonitored reports an episode's stored flag.
func (s *Server) EpisodeMonitored(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.findEpisode(id)
	return e != nil && !e.Unmon
}

// RenamePending is how many files still await renaming.
func (s *Server) RenamePending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.renames)
}

func (s *Server) seriesEditor(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := readAll(r)
	s.record(r, b)
	var body struct {
		SeriesIDs        []int  `json:"seriesIds"`
		Monitored        *bool  `json:"monitored"`
		MonitorNewItems  string `json:"monitorNewItems"`
		SeriesType       string `json:"seriesType"`
		QualityProfileID *int   `json:"qualityProfileId"`
		SeasonFolder     *bool  `json:"seasonFolder"`
	}
	if json.Unmarshal(b, &body) != nil || len(body.SeriesIDs) == 0 {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, id := range body.SeriesIDs {
		x := s.findSeries(id)
		if x == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if body.Monitored != nil {
			x.Monitored = *body.Monitored
		}
		if body.MonitorNewItems != "" {
			x.NewItems = body.MonitorNewItems
		}
		// Only the fields sent are applied (research §9).
		if body.SeriesType != "" {
			x.SeriesType = body.SeriesType
		}
		if body.QualityProfileID != nil {
			x.ProfileID = *body.QualityProfileID
		}
		if body.SeasonFolder != nil {
			x.NoSeasonFolder = !*body.SeasonFolder
		}
		out = append(out, s.seriesJSON(x))
	}
	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, out)
}

// seasonPass applies only the listed seasons; others and all episodes keep
// their flags (research §9, from SeasonPassController).
func (s *Server) seasonPass(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := readAll(r)
	s.record(r, b)
	var body struct {
		Series []struct {
			ID        int   `json:"id"`
			Monitored *bool `json:"monitored"`
			Seasons   []struct {
				SeasonNumber int  `json:"seasonNumber"`
				Monitored    bool `json:"monitored"`
			} `json:"seasons"`
		} `json:"series"`
	}
	if json.Unmarshal(b, &body) != nil || len(body.Series) == 0 {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	for _, e := range body.Series {
		x := s.findSeries(e.ID)
		if x == nil {
			// The real controller's Single() throws: a 500, not a 404.
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if e.Monitored != nil {
			x.Monitored = *e.Monitored
		}
		for _, se := range e.Seasons {
			if !slices.Contains(x.Seasons, se.SeasonNumber) {
				continue
			}
			x.Unmonitored = slices.DeleteFunc(x.Unmonitored, func(n int) bool { return n == se.SeasonNumber })
			if !se.Monitored {
				x.Unmonitored = append(x.Unmonitored, se.SeasonNumber)
			}
		}
	}
	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, map[string]any{})
}

func (s *Server) episodeMonitor(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := readAll(r)
	s.record(r, b)
	var body struct {
		EpisodeIDs []int `json:"episodeIds"`
		Monitored  bool  `json:"monitored"`
	}
	if json.Unmarshal(b, &body) != nil || len(body.EpisodeIDs) == 0 {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, id := range body.EpisodeIDs {
		if e := s.findEpisode(id); e != nil {
			e.Unmon = !body.Monitored
			out = append(out, episodeJSON(e))
		}
	}
	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, out)
}

func (s *Server) getRename(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sid, err := strconv.Atoi(r.URL.Query().Get("seriesId"))
	if err != nil {
		http.Error(w, "seriesId required", http.StatusBadRequest)
		return
	}
	season, hasSeason := 0, r.URL.Query().Has("seasonNumber")
	if hasSeason {
		season, _ = strconv.Atoi(r.URL.Query().Get("seasonNumber"))
	}
	out := []map[string]any{}
	for _, f := range s.renames {
		if f.SeriesID == sid && (!hasSeason || f.Season == season) {
			out = append(out, map[string]any{"id": f.FileID, "seriesId": f.SeriesID, "seasonNumber": f.Season, "episodeNumbers": f.Numbers,
				"episodeFileId": f.FileID, "existingPath": f.Existing, "newPath": f.New})
		}
	}
	s.writeJSON(w, out)
}

// completeRename drops the files a finished RenameFiles command named.
func (s *Server) completeRename(body map[string]any) {
	files, _ := body["files"].([]any)
	for _, f := range files {
		n, _ := f.(float64)
		s.renames = slices.DeleteFunc(s.renames, func(x renameItem) bool { return x.FileID == int(n) })
	}
}
