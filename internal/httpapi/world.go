package httpapi

import (
	"azathoth-api/internal/store"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

func ownerOK(o store.WorldOwner) bool {
	return o.PlayerID != "" && validID.MatchString(o.CharacterID) && validRegion.MatchString(o.Region)
}

func (a *API) openWorld(w http.ResponseWriter, r *http.Request) {
	var o store.WorldOwner
	if !readBody(w, r, 1024, &o) {
		return
	}
	if !ownerOK(o) {
		writeError(w, 400, "bad_request")
		return
	}
	state, err := a.Store.OpenWorld(r.Context(), o)
	if errors.Is(err, store.ErrNoCharacter) {
		writeError(w, 404, "character_not_found")
		return
	}
	if err != nil {
		a.unavailable(w, "open world", err)
		return
	}
	writeJSON(w, 200, state)
}

func validWorld(o store.WorldOwner, state store.WorldState) bool {
	return ownerOK(o) && state.Revision > 0 && state.Level >= 1 && state.Level <= 2147483647 &&
		validMap.MatchString(state.MapID) && len(state.Save) <= 1<<20 &&
		strings.HasPrefix(state.Save, "{") && json.Valid([]byte(state.Save))
}

func (a *API) saveWorld(w http.ResponseWriter, r *http.Request) {
	var req struct {
		store.WorldOwner
		store.WorldState
	}
	if !readBody(w, r, 3<<20, &req) {
		return
	}
	if !validWorld(req.WorldOwner, req.WorldState) {
		writeError(w, 400, "bad_request")
		return
	}
	rev, err := a.Store.SaveWorld(r.Context(), req.WorldOwner, req.WorldState)
	a.worldSaved(w, rev, 0, err)
}

func (a *API) checkpointWorld(w http.ResponseWriter, r *http.Request) {
	var req struct {
		store.WorldOwner
		store.WorldCheckpoint
	}
	if !readBody(w, r, 3<<20, &req) {
		return
	}
	if !validWorld(req.WorldOwner, req.WorldState) || req.GameplayRevision <= 0 {
		writeError(w, 400, "bad_request")
		return
	}
	rev, err := a.Store.CheckpointWorld(r.Context(), req.WorldOwner, req.WorldCheckpoint)
	a.worldSaved(w, rev, req.GameplayRevision, err)
}

func (a *API) worldSaved(w http.ResponseWriter, rev, gameplay int64, err error) {
	if errors.Is(err, store.ErrWorldConflict) {
		writeError(w, 409, "world_conflict")
		return
	}
	if err != nil {
		a.unavailable(w, "save world", err)
		return
	}
	result := map[string]int64{"revision": rev}
	if gameplay > 0 {
		result["gameplay_revision"] = gameplay
	}
	writeJSON(w, 200, result)
}
