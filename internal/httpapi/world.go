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

func (a *API) saveWorld(w http.ResponseWriter, r *http.Request) {
	var req struct {
		store.WorldOwner
		store.WorldState
	}
	if !readBody(w, r, 3<<20, &req) {
		return
	}
	if !ownerOK(req.WorldOwner) || req.Revision <= 0 || req.Level < 1 || req.Level > 2147483647 ||
		!validMap.MatchString(req.MapID) || len(req.Save) > 1<<20 || !strings.HasPrefix(req.Save, "{") || !json.Valid([]byte(req.Save)) {
		writeError(w, 400, "bad_request")
		return
	}
	rev, err := a.Store.SaveWorld(r.Context(), req.WorldOwner, req.WorldState)
	if errors.Is(err, store.ErrWorldConflict) {
		writeError(w, 409, "world_conflict")
		return
	}
	if err != nil {
		a.unavailable(w, "save world", err)
		return
	}
	writeJSON(w, 200, map[string]int64{"revision": rev})
}
