package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"azathoth-api/internal/store"
	"azathoth-api/internal/unityauth"
)

const serverKey = "kunci-server-untuk-pengujian-0123456789"

type fakeTokens struct{}

func (fakeTokens) Verify(_ context.Context, token string) (string, error) {
	if token == "gangguan" {
		return "", unityauth.ErrKeysUnavailable
	}
	id, ok := strings.CutPrefix(token, "token-")
	if !ok {
		return "", unityauth.ErrInvalidToken
	}
	return id, nil
}

type brokenStore struct{ store.Store }

func (brokenStore) IssueTicket(context.Context, string, [32]byte, time.Duration) error {
	return errors.New("koneksi putus ke 10.0.0.5")
}

func TestLoginAndRedeem(t *testing.T) {
	db := store.NewMemory()
	db.AddCharacter("budi", "sg", store.Character{ID: "c1", Name: "Kael", ClassID: "HERO_001", Level: 3, MapID: "MAP_001"})
	var logs bytes.Buffer
	api := &API{Tokens: fakeTokens{}, Store: db, ServerKey: serverKey, TicketTTL: time.Minute,
		Log: slog.New(slog.NewTextHandler(&logs, nil))}
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	call := func(method, path, header, value, body string, wantStatus int) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if header != "" {
			req.Header.Set(header, value)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != wantStatus {
			t.Fatalf("%s %s: status %d (%s), harusnya %d", method, path, res.StatusCode, raw, wantStatus)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	login := func(token string, status int) map[string]any {
		t.Helper()
		return call("POST", "/v1/login", "Authorization", token, "", status)
	}
	redeem := func(key, body string, status int) map[string]any {
		t.Helper()
		return call("POST", "/v1/tickets/redeem", "X-Server-Key", key, body, status)
	}
	wantCode := func(out map[string]any, code string) {
		t.Helper()
		if out["error"] != code {
			t.Fatalf("kode %v, harusnya %s", out["error"], code)
		}
	}

	wantCode(login("", 400), "bad_request") // tanpa header = login versi baru, dan badannya kosong
	wantCode(login("Basic abc", 401), "invalid_token")
	wantCode(login("Bearer palsu", 401), "invalid_token")
	wantCode(login("Bearer gangguan", 503), "unavailable")

	out := login("Bearer token-budi", 200)
	ticket, _ := out["ticket"].(string)
	if len(ticket) != 43 || out["expires_in"] != 60.0 {
		t.Fatalf("respons login: %v", out)
	}
	body := `{"region":"sg","ticket":"` + ticket + `"}`

	wantCode(redeem("", body, 401), "bad_server_key")
	wantCode(redeem("salah", body, 401), "bad_server_key")
	wantCode(redeem(serverKey, "bukan json", 400), "bad_request")
	wantCode(redeem(serverKey, `{"ticket":"`+ticket+`"}`, 400), "bad_request") // tanpa region, tiketnya tidak ikut hangus
	wantCode(redeem(serverKey, `{"ticket":"`+strings.Repeat("a", 2000)+`"}`, 400), "bad_request")

	got := redeem(serverKey, body, 200)
	chars, _ := got["characters"].([]any)
	if got["player_id"] != "budi" || len(chars) != 1 || chars[0].(map[string]any)["class_id"] != "HERO_001" {
		t.Fatalf("respons redeem: %v", got)
	}
	wantCode(redeem(serverKey, body, 404), "ticket_invalid")

	// Pemain baru harus mendapat [] dan bukan null.
	out = login("Bearer token-baru", 200)
	got = redeem(serverKey, `{"region":"sg","ticket":"`+out["ticket"].(string)+`"}`, 200)
	if chars, ok := got["characters"].([]any); !ok || len(chars) != 0 {
		t.Fatalf("characters: %v", got["characters"])
	}

	create := func(key, player, name, class string, status int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"player_id": player, "region": "sg", "slots": 1, "name": name, "class_id": class, "map_id": "MAP_001"})
		return call("POST", "/v1/characters", "X-Server-Key", key, string(raw), status)
	}
	wantCode(create("salah", "baru", "Rin", "HERO_009", 401), "bad_server_key")
	for _, name := range []string{"", "Al", "1Rin", "Rin Ito", "Rin\"", "Rín", strings.Repeat("a", 17)} {
		wantCode(create(serverKey, "baru", name, "HERO_009", 400), "bad_request")
	}
	wantCode(create(serverKey, "baru", "Rin", "MON_01", 400), "bad_request")
	wantCode(create(serverKey, "hantu", "Rin", "HERO_009", 400), "unknown_player")
	wantCode(create(serverKey, "baru", "KAEL", "HERO_009", 409), "name_taken")
	if got := create(serverKey, "baru", "Rin", "HERO_009", 200); got["name"] != "Rin" || got["level"] != 1.0 || got["id"] == "" {
		t.Fatalf("karakter: %v", got)
	}
	wantCode(create(serverKey, "baru", "Lain", "HERO_009", 409), "slots_full")

	post := func(path, key, raw string, status int) map[string]any {
		t.Helper()
		return call("POST", path, "X-Server-Key", key, raw, status)
	}
	second := func(slots string, status int) map[string]any {
		t.Helper()
		return post("/v1/characters", serverKey, `{"player_id":"baru","region":"sg","name":"Lain","class_id":"HERO_009","map_id":"MAP_001","slots":`+slots+`}`, status)
	}
	for _, slots := range []string{"0", "-1", "51", `"3"`} {
		wantCode(second(slots, 400), "bad_request")
	}
	id, _ := second("3", 200)["id"].(string)
	del := func(key, player, character string, status int) map[string]any {
		t.Helper()
		return post("/v1/characters/delete", key, `{"player_id":"`+player+`","region":"sg","character_id":"`+character+`"}`, status)
	}
	enter := func(player, character, region string, status int) map[string]any {
		t.Helper()
		return post("/v1/characters/enter", serverKey, `{"player_id":"`+player+`","region":"`+region+`","character_id":"`+character+`"}`, status)
	}
	enter("baru", id, "sg", 200)
	wantCode(enter("baru", id, "us", 404), "character_not_found")
	wantCode(enter("budi", id, "sg", 404), "character_not_found")
	wantCode(enter("baru", id, "", 400), "bad_request")
	wantCode(enter("baru", id, "SG'; --", 400), "bad_request")
	account := func(token string, status int) map[string]any {
		t.Helper()
		return call("GET", "/v1/account", "Authorization", token, "", status)
	}
	wantCode(account("", 401), "invalid_token")
	wantCode(account("Bearer palsu", 401), "invalid_token")
	if got := account("Bearer token-baru", 200); got["player_id"] != "baru" || fmt.Sprint(got["regions"]) != "[map[characters:2 id:sg]]" {
		t.Fatalf("akun: %v", got)
	}
	call("GET", "/ping", "", "", "", 204)
	wantCode(del("salah", "baru", id, 401), "bad_server_key")
	wantCode(del(serverKey, "", id, 400), "bad_request")
	wantCode(del(serverKey, "baru", "1 OR 1=1", 400), "bad_request")
	wantCode(del(serverKey, "budi", id, 404), "character_not_found")
	del(serverKey, "baru", id, 200)
	del(serverKey, "baru", id, 200)
	second("2", 200)

	db.SetBanned("budi", true)
	wantCode(login("Bearer token-budi", 403), "account_banned")
	wantCode(account("Bearer token-budi", 403), "account_banned")

	call("GET", "/healthz", "", "", "", 200)
	call("GET", "/v1/login", "", "", "", 405)

	api.Store = brokenStore{db}
	wantCode(login("Bearer token-budi", 503), "unavailable") // detail internal tidak bocor ke pemain

	for _, secret := range []string{ticket, "token-budi", serverKey} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("rahasia %q tertulis di log", secret)
		}
	}
}

func TestEmptyServerKeyNeverMatches(t *testing.T) {
	api := &API{Tokens: fakeTokens{}, Store: store.NewMemory(), Log: slog.New(slog.DiscardHandler)}
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/tickets/redeem", strings.NewReader(`{"ticket":"x"}`)))
	if rec.Code != 401 {
		t.Fatalf("status %d", rec.Code)
	}
}
