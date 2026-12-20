package server

import (
	"encoding/json"
	"net/http"

	"popcorn/internal/media"
)

func (a *App) itemSegments(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	segs, err := a.store.Segments(r.Context(), item.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, segs)
}

// importSegments accepts segments from providers (imports, detectors, sync jobs).
func (a *App) importSegments(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var segs []media.Segment
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&segs); err != nil {
		http.Error(w, "invalid segments: "+err.Error(), http.StatusBadRequest)
		return
	}
	for _, seg := range segs {
		if err := media.ValidateSegment(seg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	stored, skipped, err := a.store.ReplaceSegments(r.Context(), segs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"stored": stored, "skipped": skipped})
}
