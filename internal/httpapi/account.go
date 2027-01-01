package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"azathoth-api/internal/googleplay"
	"azathoth-api/internal/store"
	"azathoth-api/internal/unityauth"
)

// GoogleChecker nil berarti belum diatur di .env; pemain mendapat provider_unavailable. UnityAccounts juga begitu.
type GoogleChecker interface {
	Player(ctx context.Context, code string) (googleplay.Player, error)
}

const (
	sessionPrefix = "azs_"
	guestPrefix   = "azg_"
	proofLimit    = 16 << 10 // token Unity jauh lebih panjang daripada permintaan lain
)

var (
	validPlatform = regexp.MustCompile(`^[a-z]{1,16}$`)
	validVersion  = regexp.MustCompile(`^[0-9A-Za-z.+_-]{0,32}$`)

	errProviderUnavailable = errors.New("penyedia akun belum diatur")
	errBadProvider         = errors.New("penyedia akun tidak dikenal")
)

// newSecret: 32 byte acak. Awalan membuat jenisnya terbaca dan mudah dicari kalau bocor ke tempat lain.
func newSecret(prefix string) string {
	raw := make([]byte, 32)
	rand.Read(raw) // crypto/rand menghentikan program kalau sumber acak gagal, jadi tidak ada error yang terlewat
	return prefix + base64.RawURLEncoding.EncodeToString(raw)
}

func guestIdentity(key string) store.Identity {
	sum := sha256.Sum256([]byte(key))
	return store.Identity{Provider: store.ProviderGuest, ExternalID: hex.EncodeToString(sum[:])}
}

// identify memeriksa bukti dari HP ke penyedianya. ID pemain tidak pernah diambil dari kiriman HP.
func (a *API) identify(ctx context.Context, provider, token string) (store.Identity, error) {
	switch provider {
	case store.ProviderGoogle:
		if a.Google == nil {
			return store.Identity{}, errProviderUnavailable
		}
		player, err := a.Google.Player(ctx, token)
		return store.Identity{Provider: provider, ExternalID: player.ID, Name: player.Name, Avatar: player.Avatar}, err
	case store.ProviderUnity:
		if a.UnityAccounts == nil {
			return store.Identity{}, errProviderUnavailable
		}
		id, err := a.UnityAccounts.Verify(ctx, token)
		return store.Identity{Provider: provider, ExternalID: id}, err
	case store.ProviderApple:
		return store.Identity{}, errProviderUnavailable // menunggu versi iPhone; tabelnya sudah siap
	}
	return store.Identity{}, errBadProvider
}

// refuse menjawab semua kegagalan yang mungkin saat login, menautkan, dan memakai sesi.
func (a *API) refuse(w http.ResponseWriter, action string, err error) {
	switch {
	case errors.Is(err, errBadProvider):
		writeError(w, http.StatusBadRequest, "bad_request")
	case errors.Is(err, unityauth.ErrInvalidToken), errors.Is(err, googleplay.ErrInvalidCode), errors.Is(err, store.ErrUnknownIdentity):
		a.Log.Info(action+" ditolak", "alasan", err)
		writeError(w, http.StatusUnauthorized, "invalid_token")
	case errors.Is(err, store.ErrSessionInvalid):
		writeError(w, http.StatusUnauthorized, "invalid_session")
	case errors.Is(err, store.ErrBanned):
		writeError(w, http.StatusForbidden, "account_banned")
	case errors.Is(err, store.ErrOtherAccountBanned):
		writeError(w, http.StatusForbidden, "other_account_banned")
	case errors.Is(err, store.ErrAlreadyLinked):
		writeError(w, http.StatusConflict, "already_linked")
	case errors.Is(err, errProviderUnavailable):
		writeError(w, http.StatusServiceUnavailable, "provider_unavailable")
	default:
		a.unavailable(w, action, err)
	}
}

type sessionResponse struct {
	SessionID string `json:"session_id"`
	ExpiresIn int    `json:"expires_in"`
	New       bool   `json:"new"`                 // pemain baru saja dibuat
	GuestKey  string `json:"guest_key,omitempty"` // hanya saat tamu dibuat; HP wajib menyimpannya
	accountResponse
}

// platformLogin: jalan masuk utama. Google di Android; tamu hanya kalau tidak ada akun platform.
func (a *API) platformLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider   string `json:"provider"`
		Token      string `json:"token"`
		Platform   string `json:"platform"`
		AppVersion string `json:"app_version"`
	}
	if !readBody(w, r, proofLimit, &body) {
		return
	}
	if !validPlatform.MatchString(body.Platform) || !validVersion.MatchString(body.AppVersion) {
		writeError(w, http.StatusBadRequest, "bad_request")
		return
	}

	var who store.Identity
	var err error
	guestKey, create := "", true
	switch body.Provider {
	case store.ProviderGuest:
		// Tanpa kunci: tamu baru. Dengan kunci: harus sudah dikenal, supaya kunci karangan tidak menjadi akun.
		if key := body.Token; key == "" {
			guestKey = newSecret(guestPrefix)
			who = guestIdentity(guestKey)
		} else {
			who, create = guestIdentity(key), false
		}
	case store.ProviderUnity:
		err = errBadProvider // Akun Unity ditautkan dari dalam game lewat /v1/links
	default:
		who, err = a.identify(r.Context(), body.Provider, body.Token)
	}
	if err != nil {
		a.refuse(w, "login", err)
		return
	}

	sessionID := newSecret(sessionPrefix)
	playerID, created, err := a.Store.Login(r.Context(), who, store.NewSession{Hash: sha256.Sum256([]byte(sessionID)), TTL: a.SessionTTL,
		Platform: body.Platform, AppVersion: body.AppVersion}, create)
	if err != nil {
		a.refuse(w, "login", err)
		return
	}
	account, err := a.accountOf(r.Context(), playerID)
	if err != nil {
		a.refuse(w, "membaca akun", err)
		return
	}
	a.Log.Info("login", "player", playerID, "lewat", who.Provider, "platform", body.Platform, "baru", created)
	writeJSON(w, http.StatusOK, sessionResponse{sessionID, int(a.SessionTTL / time.Second), created, guestKey, account})
}

func (a *API) accountOf(ctx context.Context, playerID string) (accountResponse, error) {
	regions, err := a.Store.Regions(ctx, playerID)
	if err != nil {
		return accountResponse{}, err
	}
	links, err := a.Store.Links(ctx, playerID)
	return accountResponse{playerID, regions, links}, err
}

func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

// session mengenali pemain dari session_id. ok false berarti jawabannya sudah ditulis.
func (a *API) session(w http.ResponseWriter, r *http.Request) (playerID string, hash [32]byte, ok bool) {
	id := bearer(r)
	if !strings.HasPrefix(id, sessionPrefix) {
		a.refuse(w, "sesi", store.ErrSessionInvalid)
		return "", hash, false
	}
	hash = sha256.Sum256([]byte(id))
	playerID, err := a.Store.Session(r.Context(), hash, a.SessionTTL)
	if err != nil {
		a.refuse(w, "membaca sesi", err)
	}
	return playerID, hash, err == nil
}

// ticket menukar session_id dengan tiket sekali pakai. Hanya tiket ini yang dikirim lewat UDP ke game server.
func (a *API) ticket(w http.ResponseWriter, r *http.Request) {
	if playerID, _, ok := a.session(w, r); ok {
		a.issueTicket(w, r, playerID)
	}
}

type linkResponse struct {
	Status string `json:"status"` // linked atau switched
	accountResponse
}

type conflictResponse struct {
	Error   string               `json:"error"`
	Current store.AccountSummary `json:"current"`
	Other   store.AccountSummary `json:"other"`
}

// link menautkan Akun Unity (atau Google, untuk tamu) ke pemain yang sedang bermain.
//
// Pemain membuat atau membuka Akun Unity di browser; bagi backend keduanya sama. Kalau akun itu sudah memegang pemain
// lain, jawabannya 409 berisi kedua akun, dan game bertanya dulu. Baru setelah pemain setuju, game mengirim ulang
// dengan switch_to, dan perangkat ini pindah ke pemain itu.
func (a *API) link(w http.ResponseWriter, r *http.Request) {
	// Sesi diperiksa lebih dulu, supaya kode Google sekali pakai tidak terbuang untuk sesi yang sudah habis.
	current, hash, ok := a.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Provider string `json:"provider"`
		Token    string `json:"token"`
		SwitchTo string `json:"switch_to"`
	}
	if !readBody(w, r, proofLimit, &body) {
		return
	}
	who, err := a.identify(r.Context(), body.Provider, body.Token)
	if err != nil {
		a.refuse(w, "menautkan akun", err)
		return
	}
	result, err := a.Store.Link(r.Context(), hash, who, body.SwitchTo)
	if errors.Is(err, store.ErrLinkedToOther) {
		writeJSON(w, http.StatusConflict, conflictResponse{"linked_to_other", result.Current, result.Other})
		return
	}
	if err != nil {
		a.refuse(w, "menautkan akun", err)
		return
	}
	account, err := a.accountOf(r.Context(), result.PlayerID)
	if err != nil {
		a.refuse(w, "membaca akun", err)
		return
	}
	status := "linked"
	if result.Switched {
		status = "switched"
	}
	a.Log.Info("tautan akun", "player", result.PlayerID, "lewat", who.Provider, "hasil", status, "sebelumnya", current)
	writeJSON(w, http.StatusOK, linkResponse{status, account})
}
