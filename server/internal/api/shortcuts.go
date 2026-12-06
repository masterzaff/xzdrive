package api

import "net/http"

// --- favorites ---

func (s *Server) listFavorites(w http.ResponseWriter, r *http.Request) {
	fs, err := s.vfs.Favorites(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fs)
}

func (s *Server) addFavorite(w http.ResponseWriter, r *http.Request) {
	var req pathReq
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Path == "" {
		s.fail(w, r, badRequest("missing path"))
		return
	}
	f, err := s.vfs.AddFavorite(r.Context(), req.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) removeFavorite(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err == nil {
		err = s.vfs.RemoveFavorite(r.Context(), p)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- recent ---

func (s *Server) listRecent(w http.ResponseWriter, r *http.Request) {
	rs, err := s.vfs.Recent(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

func (s *Server) clearRecent(w http.ResponseWriter, r *http.Request) {
	if err := s.vfs.ClearRecent(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
