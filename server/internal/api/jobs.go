package api

import (
	"context"
	"net/http"

	"xzdrive/internal/jobs"
	"xzdrive/internal/vfs"
)

const (
	jobTransfer      = "transfer"
	jobConvert       = "convert"
	maxTransferItems = 10000
)

type convertParams struct {
	Paths     []string `json:"paths"`
	Encrypt   bool     `json:"encrypt"`
	SetPolicy bool     `json:"setPolicy,omitempty"`
}

type transferParams struct {
	Move  bool               `json:"move"`
	Items []vfs.TransferItem `json:"items"`
}

func (s *Server) startJobs(ctx context.Context) error {
	s.jobs = jobs.New(s.st, s.log)
	s.jobs.Register(jobTransfer, func(ctx context.Context, r *jobs.Run) error {
		var p transferParams
		if err := r.Params(&p); err != nil {
			return jobs.Permanent(err)
		}
		return s.vfs.Transfer(ctx, p.Items, p.Move, r)
	})
	s.jobs.Register(jobConvert, func(ctx context.Context, r *jobs.Run) error {
		var p convertParams
		if err := r.Params(&p); err != nil {
			return jobs.Permanent(err)
		}
		return s.vfs.ConvertMany(ctx, p.Paths, p.Encrypt, p.SetPolicy, r)
	})
	if err := s.startBackups(ctx); err != nil { // registers its job kind
		return err
	}
	return s.jobs.Start(ctx)
}

func (s *Server) createConvert(w http.ResponseWriter, r *http.Request) {
	var req convertParams
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.Paths) == 0 || len(req.Paths) > maxTransferItems {
		s.fail(w, r, badRequest("paths must hold 1 to 10000 entries"))
		return
	}
	j, err := s.jobs.Enqueue(r.Context(), jobConvert, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

func (s *Server) createTransfer(w http.ResponseWriter, r *http.Request) {
	var req transferParams
	if err := decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.Items) == 0 || len(req.Items) > maxTransferItems {
		s.fail(w, r, badRequest("items must hold 1 to 10000 entries"))
		return
	}
	for _, it := range req.Items {
		if it.From == "" || it.To == "" {
			s.fail(w, r, badRequest("each item needs from and to"))
			return
		}
	}
	j, err := s.jobs.Enqueue(r.Context(), jobTransfer, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	js, err := s.jobs.List(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if js == nil {
		js = []jobs.View{}
	}
	writeJSON(w, http.StatusOK, js)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobs.Retry(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	if err := s.jobs.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clearJobs(w http.ResponseWriter, r *http.Request) {
	if err := s.jobs.Clear(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
