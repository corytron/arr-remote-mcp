package fake

import (
	"net/http"
	"strconv"
)

// One episode file by id, and its delete (#103). In this fake a file holds
// one episode, and its id is fileIDOf.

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

func (s *Server) episodeOfFile(id int) *episode {
	for _, e := range s.episodes {
		if e.HasFile && fileIDOf(e) == id {
			return e
		}
	}
	return nil
}

func (s *Server) episodeFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	e := s.episodeOfFile(id)
	if e == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.writeJSON(w, s.fileJSON(e))
}

// deleteEpisodeFile is DELETE /episodefile/{id}: the episode loses its file
// and, with "Unmonitor Deleted Episodes" on, is no longer monitored.
func (s *Server) deleteEpisodeFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r, nil)
	id, _ := strconv.Atoi(r.PathValue("id"))
	e := s.episodeOfFile(id)
	if e == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Episode file not found"}`))
		return
	}
	e.HasFile = false
	if s.autoUnmonitor {
		e.Unmon = true
	}
	s.writeJSON(w, map[string]any{})
}
