// Package httpapi berisi endpoint login dan akun pemain, serta penukaran tiket dan urusan karakter oleh game server.
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"azathoth-api/internal/store"
	"azathoth-api/internal/unityauth"
)

type TokenVerifier interface {
	Verify(ctx context.Context, token string) (playerID string, err error)
}

type API struct {
	Tokens        TokenVerifier // access token Unity Authentication, hanya untuk versi game yang lama
	Google        GoogleChecker
	UnityAccounts TokenVerifier // ID token Akun Unity, untuk ditautkan di Pengaturan
	Store         store.Store
	ServerKey     string
	TicketTTL     time.Duration
	SessionTTL    time.Duration
	Log           *slog.Logger
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /v1/account", a.account)
	mux.HandleFunc("POST /v1/login", a.login)
	mux.HandleFunc("POST /v1/tickets", a.ticket)
	mux.HandleFunc("POST /v1/links", a.link)
	mux.HandleFunc("POST /v1/tickets/redeem", a.serverOnly(a.redeem))
	mux.HandleFunc("POST /v1/characters", a.serverOnly(a.createCharacter))
	mux.HandleFunc("POST /v1/world/open", a.serverOnly(a.openWorld))
	mux.HandleFunc("POST /v1/world/save", a.serverOnly(a.saveWorld))
	mux.HandleFunc("POST /v1/world/checkpoint", a.serverOnly(a.checkpointWorld))
	mux.HandleFunc("POST /v1/characters/enter", a.serverOnly(a.enterWorld))
	mux.HandleFunc("POST /v1/characters/delete", a.serverOnly(a.deleteCharacter))
	mux.HandleFunc("GET /healthz", a.health)
	return mux
}

type loginResponse struct {
	Ticket    string `json:"ticket"`
	ExpiresIn int    `json:"expires_in"`
}

// legacyPlayer mengenali pemain versi game yang lama dari token Unity Authentication. ok false berarti jawabannya
// sudah ditulis. Hapus bersama legacyLogin setelah semua pemain memakai versi baru.
func (a *API) legacyPlayer(w http.ResponseWriter, r *http.Request) (playerID string, ok bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return "", false
	}
	playerID, err := a.Tokens.Verify(r.Context(), token)
	switch {
	case errors.Is(err, unityauth.ErrInvalidToken):
		a.Log.Info("login ditolak", "alasan", err)
		writeError(w, http.StatusUnauthorized, "invalid_token")
	case err != nil:
		a.unavailable(w, "verifikasi token", err)
	}
	return playerID, err == nil
}

type accountResponse struct {
	PlayerID string                `json:"player_id"`
	Regions  []store.RegionSummary `json:"regions"` // yang terakhir dimainkan lebih dulu; kosong = belum punya karakter
	Links    []store.AccountLink   `json:"links"`
}

// account memeriksa session_id saat game dibuka, dan memberi tahu di region mana saja akun ini punya karakter.
func (a *API) account(w http.ResponseWriter, r *http.Request) {
	var playerID string
	var ok bool
	if strings.HasPrefix(bearer(r), sessionPrefix) {
		playerID, _, ok = a.session(w, r)
	} else {
		playerID, ok = a.legacyPlayer(w, r)
	}
	if !ok {
		return
	}
	account, err := a.accountOf(r.Context(), playerID)
	if err != nil {
		a.refuse(w, "membaca akun", err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

// login: versi game yang lama mengirim token Unity di header, versi baru mengirim akun platform di badan permintaan.
func (a *API) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		a.platformLogin(w, r)
	} else if playerID, ok := a.legacyPlayer(w, r); ok {
		a.issueTicket(w, r, playerID)
	}
}

func (a *API) issueTicket(w http.ResponseWriter, r *http.Request, playerID string) {
	ticket := newSecret("")
	switch err := a.Store.IssueTicket(r.Context(), playerID, sha256.Sum256([]byte(ticket)), a.TicketTTL); {
	case errors.Is(err, store.ErrBanned):
		writeError(w, http.StatusForbidden, "account_banned")
	case err != nil:
		a.unavailable(w, "membuat tiket", err)
	default:
		a.Log.Info("tiket dibuat", "player", playerID)
		writeJSON(w, http.StatusOK, loginResponse{ticket, int(a.TicketTTL / time.Second)})
	}
}

type redeemResponse struct {
	PlayerID   string            `json:"player_id"`
	Characters []store.Character `json:"characters"`
}

// serverOnly: hanya untuk game server FishNet, dibuktikan dengan X-Server-Key.
func (a *API) serverOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Dibandingkan dalam bentuk hash dan waktu tetap, supaya kunci tidak bisa ditebak dari lama respons.
		got, want := sha256.Sum256([]byte(r.Header.Get("X-Server-Key"))), sha256.Sum256([]byte(a.ServerKey))
		if a.ServerKey == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			a.Log.Warn("kunci server salah", "dari", r.RemoteAddr)
			writeError(w, http.StatusUnauthorized, "bad_server_key")
			return
		}
		next(w, r)
	}
}

func (a *API) redeem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ticket string `json:"ticket"`
		Region string `json:"region"`
	}
	if !readBody(w, r, 1<<10, &body) {
		return
	}
	if body.Ticket == "" || !validRegion.MatchString(body.Region) {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}

	playerID, characters, err := a.Store.RedeemTicket(r.Context(), sha256.Sum256([]byte(body.Ticket)), body.Region)
	switch {
	case errors.Is(err, store.ErrTicketInvalid):
		writeError(w, http.StatusNotFound, "ticket_invalid")
	case errors.Is(err, store.ErrBanned):
		writeError(w, http.StatusForbidden, "account_banned")
	case err != nil:
		a.unavailable(w, "menukar tiket", err)
	default:
		a.Log.Info("tiket ditukar", "player", playerID, "karakter", len(characters))
		writeJSON(w, http.StatusOK, redeemResponse{playerID, characters})
	}
}

// Lapisan kedua. Aturan nama yang dilihat pemain ada di CharacterCreationConfig milik Unity.
var (
	validName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{2,15}$`)
	validHero = regexp.MustCompile(`^HERO_[0-9]{3,6}$`)
	validMap  = regexp.MustCompile(`^MAP_[0-9]{3,6}$`)
	validID   = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

	validRegion = regexp.MustCompile(`^[a-z0-9-]{1,16}$`)
)

// maxSlots hanya pagar terhadap angka yang salah ketik di game server. Jumlah slot sebenarnya datang dari sana.
const maxSlots = 50

// createCharacter: game server sudah memastikan siapa pemainnya dan bahwa kelasnya boleh dipilih di awal.
func (a *API) createCharacter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PlayerID string `json:"player_id"`
		Region   string `json:"region"`
		Name     string `json:"name"`
		ClassID  string `json:"class_id"`
		MapID    string `json:"map_id"`
		Slots    int    `json:"slots"`
	}
	if !readBody(w, r, 1<<10, &body) {
		return
	}
	if body.PlayerID == "" || !validRegion.MatchString(body.Region) || !validName.MatchString(body.Name) || !validHero.MatchString(body.ClassID) || !validMap.MatchString(body.MapID) ||
		body.Slots < 1 || body.Slots > maxSlots {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}

	made, err := a.Store.CreateCharacter(r.Context(), body.PlayerID,
		store.NewCharacter{Region: body.Region, Name: body.Name, ClassID: body.ClassID, MapID: body.MapID, Slots: body.Slots})
	switch {
	case errors.Is(err, store.ErrNameTaken):
		writeError(w, http.StatusConflict, "name_taken")
	case errors.Is(err, store.ErrSlotsFull):
		writeError(w, http.StatusConflict, "slots_full")
	case errors.Is(err, store.ErrUnknownPlayer):
		writeError(w, http.StatusBadRequest, "unknown_player")
	case err != nil:
		a.unavailable(w, "membuat karakter", err)
	default:
		a.Log.Info("karakter dibuat", "player", body.PlayerID, "region", body.Region, "nama", made.Name, "kelas", made.ClassID)
		writeJSON(w, http.StatusOK, made)
	}
}

// ownCharacter: badan permintaan untuk satu karakter yang sudah ada.
type ownCharacter struct {
	PlayerID    string `json:"player_id"`
	CharacterID string `json:"character_id"`
	Region      string `json:"region"`
}

func (a *API) enterWorld(w http.ResponseWriter, r *http.Request) {
	a.changeCharacter(w, r, "karakter masuk dunia", func(c ownCharacter) error {
		return a.Store.EnterWorld(r.Context(), c.PlayerID, c.CharacterID, c.Region)
	})
}

func (a *API) deleteCharacter(w http.ResponseWriter, r *http.Request) {
	a.changeCharacter(w, r, "karakter dihapus", func(c ownCharacter) error {
		return a.Store.DeleteCharacter(r.Context(), c.PlayerID, c.CharacterID)
	})
}

func (a *API) changeCharacter(w http.ResponseWriter, r *http.Request, action string, change func(ownCharacter) error) {
	var body ownCharacter
	if !readBody(w, r, 1<<10, &body) {
		return
	}
	if body.PlayerID == "" || !validID.MatchString(body.CharacterID) || !validRegion.MatchString(body.Region) {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}
	switch err := change(body); {
	case errors.Is(err, store.ErrNoCharacter):
		writeError(w, http.StatusNotFound, "character_not_found")
	case err != nil:
		a.unavailable(w, action, err)
	default:
		a.Log.Info(action, "player", body.PlayerID, "karakter", body.CharacterID)
		writeJSON(w, http.StatusOK, map[string]string{"id": body.CharacterID})
	}
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.Ping(r.Context()); err != nil {
		a.unavailable(w, "healthz", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) unavailable(w http.ResponseWriter, action string, err error) {
	a.Log.Error("gagal "+action, "error", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable")
}

// readBody menulis jawabannya sendiri kalau isinya bukan JSON atau terlalu besar.
func readBody(w http.ResponseWriter, r *http.Request, limit int64, body any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
