package fake

import "net/http"

// mediaManagement is GET /config/mediamanagement: the recycle bin setting.
func (s *Radarr) mediaManagement(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, map[string]any{"recycleBin": s.RecycleBin, "recycleBinCleanupDays": 7, "autoUnmonitorPreviouslyDownloadedMovies": s.AutoUnmonitor})
}
