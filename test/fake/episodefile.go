package fake

import (
	"net/http"
	"strconv"
)

// One episode file by id, and its delete (#103). A file's id is fileIDOf;
// it holds one episode unless ShareFile adds another.

func (s *Server) registerEpisodeFile(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v3/episodefile/{id}", s.episodeFile)
	mux.HandleFunc("DELETE /api/v3/episodefile/{id}", s.deleteEpisodeFile)
}

// SetMediaManagement sets what GET /config/mediamanagement reports: the
// recycle bin path ("" = none) and "Unmonitor Deleted Episodes".
func (s *Server) SetMediaManagement(recycleBin string, autoUnmonitor bool) {
	s.Set(func(s *Server) { s.recycleBin, s.autoUnmonitor = recycleBin, autoUnmonitor })
}

// EpisodeState reports whether an episode has a file and is monitored.
func (s *Server) EpisodeState(id int) (hasFile, monitored bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.episodes {
		if e.ID == id {
			return e.HasFile, !e.Unmon
		}
	}
	return false, false
}

// ShareFile makes episode second part of episode first's file (a double
// episode), and sets whether second is monitored.
func (s *Server) ShareFile(first, second int, secondMonitored bool) {
	s.Set(func(s *Server) {
		for _, e := range s.episodes {
			if e.ID == second {
				e.HasFile, e.FileOf, e.Unmon = true, first, !secondMonitored
			}
		}
	})
}

// episodesOfFile are the episodes one file holds, the file's own first.
func (s *Server) episodesOfFile(id int) []*episode {
	var out []*episode
	for _, e := range s.episodes {
		if e.HasFile && fileIDOf(e) == id {
			out = append(out, e)
		}
	}
	return out
}

func (s *Server) episodeFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	eps := s.episodesOfFile(id)
	if len(eps) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.writeJSON(w, s.fileJSON(eps[0]))
}

// deleteEpisodeFile is DELETE /episodefile/{id}: its episodes lose the file
// and, with "Unmonitor Deleted Episodes" on, are no longer monitored.
func (s *Server) deleteEpisodeFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r, nil)
	id, _ := strconv.Atoi(r.PathValue("id"))
	eps := s.episodesOfFile(id)
	if len(eps) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Episode file not found"}`))
		return
	}
	for _, e := range eps {
		e.HasFile, e.FileOf = false, 0
		if s.autoUnmonitor {
			e.Unmon = true
		}
	}
	s.writeJSON(w, map[string]any{})
}
