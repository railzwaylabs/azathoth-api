package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"azathoth-api/internal/googleplay"
	"azathoth-api/internal/store"
)

type fakeGoogle struct{}

func (fakeGoogle) Player(_ context.Context, code string) (googleplay.Player, error) {
	if code == "gangguan" {
		return googleplay.Player{}, googleplay.ErrUnavailable
	}
	id, ok := strings.CutPrefix(code, "kode-")
	if !ok {
		return googleplay.Player{}, googleplay.ErrInvalidCode
	}
	return googleplay.Player{ID: id, Name: "Nama " + id, Avatar: "https://contoh.test/" + id}, nil
}

func TestPlatformAccounts(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testPlatformAccounts(t, store.NewMemory()) })
	t.Run("postgres", func(t *testing.T) {
		url := os.Getenv("AZ_TEST_HTTP_DATABASE_URL")
		if url == "" {
			t.Skip("AZ_TEST_HTTP_DATABASE_URL kosong")
		}
		db, err := store.OpenPostgres(context.Background(), url)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		testPlatformAccounts(t, db)
	})
}

func testPlatformAccounts(t *testing.T, db store.Store) {
	var logs bytes.Buffer
	api := &API{Tokens: fakeTokens{}, Google: fakeGoogle{}, UnityAccounts: fakeTokens{}, Store: db, ServerKey: serverKey,
		TicketTTL: time.Minute, SessionTTL: 24 * time.Hour, Log: slog.New(slog.NewTextHandler(&logs, nil))}
	server := httptest.NewServer(api.Handler())
	defer server.Close()
	run := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "") // database tes boleh dipakai berulang

	type reply map[string]any
	call := func(method, path, session string, body any, status int, code string) reply {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, server.URL+path, bytes.NewReader(raw))
		if key, ok := strings.CutPrefix(session, "server:"); ok {
			req.Header.Set("X-Server-Key", key)
		} else if session != "" {
			req.Header.Set("Authorization", "Bearer "+session)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		text, _ := io.ReadAll(res.Body)
		var out reply
		_ = json.Unmarshal(text, &out)
		if got, _ := out["error"].(string); res.StatusCode != status || got != code {
			t.Fatalf("%s %s %s: %d %s, harusnya %d %q", method, path, raw, res.StatusCode, text, status, code)
		}
		return out
	}
	login := func(provider, token, platform string, status int, code string) reply {
		t.Helper()
		return call("POST", "/v1/login", "", map[string]string{"provider": provider, "token": token, "platform": platform, "app_version": "0.1.0"}, status, code)
	}
	link := func(session, provider, token, switchTo string, status int, code string) reply {
		t.Helper()
		return call("POST", "/v1/links", session, map[string]string{"provider": provider, "token": token, "switch_to": switchTo}, status, code)
	}
	// Dari tiket sampai karakter dibuat, seperti yang dilakukan game server.
	play := func(session, wantPlayer, hero string) (characters []string) {
		t.Helper()
		ticket := call("POST", "/v1/tickets", session, nil, 200, "")
		if ticket["expires_in"] != 60.0 {
			t.Fatalf("tiket: %v", ticket)
		}
		got := call("POST", "/v1/tickets/redeem", "server:"+serverKey, map[string]any{"ticket": ticket["ticket"], "region": "sg"}, 200, "")
		if got["player_id"] != wantPlayer {
			t.Fatalf("tiket membuka %v, harusnya %s", got["player_id"], wantPlayer)
		}
		if hero != "" {
			call("POST", "/v1/characters", "server:"+serverKey, map[string]any{"player_id": wantPlayer, "region": "sg", "name": hero,
				"class_id": "HERO_001", "map_id": "MAP_001", "slots": 3}, 200, "")
		}
		for _, c := range got["characters"].([]any) {
			characters = append(characters, c.(map[string]any)["name"].(string))
		}
		return characters
	}
	text := func(r reply, key string) string { t.Helper(); s, _ := r[key].(string); return s }
	compact := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }

	// Android, pertama kali.
	g1, u1 := "g1"+run, "u1"+run
	android := login("google_play_games", "kode-"+g1, "android", 200, "")
	p1, a1 := text(android, "player_id"), text(android, "session_id")
	if android["new"] != true || len(p1) != 9 || !strings.HasPrefix(a1, "azs_") || len(a1) != 47 || android["expires_in"] != 86400.0 ||
		compact(android["regions"]) != "[]" || android["guest_key"] != nil ||
		compact(android["links"]) != `[{"avatar":"https://contoh.test/`+g1+`","name":"Nama `+g1+`","provider":"google_play_games"}]` {
		t.Fatalf("login: %v", android)
	}
	if names := play(a1, p1, "Astra"+run[8:]+"a"); len(names) != 0 {
		t.Fatalf("pemain baru punya %v", names)
	}
	account := call("GET", "/v1/account", a1, nil, 200, "")
	if account["player_id"] != p1 || compact(account["regions"]) != `[{"characters":1,"id":"sg"}]` {
		t.Fatalf("akun: %v", account)
	}
	if again := login("google_play_games", "kode-"+g1, "android", 200, ""); again["new"] != false || again["player_id"] != p1 {
		t.Fatalf("login kedua: %v", again)
	}

	// Menautkan Akun Unity, baik yang baru dibuat maupun yang sudah ada: permintaannya sama.
	if got := link(a1, "unity", "token-"+u1, "", 200, ""); got["status"] != "linked" || got["player_id"] != p1 || len(got["links"].([]any)) != 2 {
		t.Fatalf("menautkan: %v", got)
	}
	link(a1, "unity", "token-"+u1, "", 200, "")
	link(a1, "unity", "token-lain"+run, "", 409, "already_linked")

	// iPhone: tamu dulu, karena login Apple belum ada di game.
	iphone := login("guest", "", "ios", 200, "")
	p2, i1, key := text(iphone, "player_id"), text(iphone, "session_id"), text(iphone, "guest_key")
	if p2 == p1 || !strings.HasPrefix(key, "azg_") || compact(iphone["links"]) != "[]" {
		t.Fatalf("tamu: %v", iphone)
	}
	play(i1, p2, "Bima"+run[8:]+"b")
	conflict := link(i1, "unity", "token-"+u1, "", 409, "linked_to_other")
	want := `{"characters":[{"class_id":"HERO_001","name":"Astra` + run[8:] + `a","region":"sg"}],"player_id":"` + p1 + `"}`
	if compact(conflict["other"]) != want || conflict["current"].(map[string]any)["player_id"] != p2 {
		t.Fatalf("konflik: %v, harusnya %s", conflict, want)
	}
	if got := call("GET", "/v1/account", i1, nil, 200, ""); got["player_id"] != p2 {
		t.Fatal("pindah sebelum pemain setuju")
	}
	link(i1, "unity", "token-"+u1, p2, 409, "linked_to_other")
	if got := link(i1, "unity", "token-"+u1, p1, 200, ""); got["status"] != "switched" || got["player_id"] != p1 || compact(got["regions"]) != `[{"characters":1,"id":"sg"}]` {
		t.Fatalf("pindah: %v", got)
	}
	if names := play(i1, p1, ""); len(names) != 1 || !strings.HasPrefix(names[0], "Astra") {
		t.Fatalf("karakter di iPhone: %v", names)
	}
	if names := play(a1, p1, ""); len(names) != 1 { // Android tidak ikut keluar
		t.Fatalf("karakter di Android: %v", names)
	}
	if got := login("guest", key, "ios", 200, ""); got["player_id"] != p1 || got["guest_key"] != nil || got["new"] != false {
		t.Fatalf("iPhone dibuka lagi: %v", got)
	}

	// Permintaan yang salah.
	login("google_play_games", "palsu", "android", 401, "invalid_token")
	login("google_play_games", "gangguan", "android", 503, "unavailable")
	login("apple_game_center", "x", "ios", 503, "provider_unavailable")
	login("unity", "token-"+u1, "android", 400, "bad_request") // hanya bisa ditautkan dari dalam game
	login("facebook", "x", "android", 400, "bad_request")
	login("guest", "azg_karangan", "android", 401, "invalid_token")
	login("guest", "", "", 400, "bad_request")
	login("guest", "", "Android 15", 400, "bad_request")
	link(a1, "guest", "x", "", 400, "bad_request")
	link(a1, "unity", "palsu", "", 401, "invalid_token")
	link(a1, "unity", "gangguan", "", 503, "unavailable")
	link("", "unity", "token-"+u1, "", 401, "invalid_session")
	link("azs_karangan", "unity", "token-"+u1, "", 401, "invalid_session")
	link("token-budi", "unity", "token-"+u1, "", 401, "invalid_session") // token lama bukan sesi
	call("POST", "/v1/tickets", "azs_karangan", nil, 401, "invalid_session")
	call("GET", "/v1/account", "azs_karangan", nil, 401, "invalid_session")
	call("POST", "/v1/tickets/redeem", "", map[string]any{"ticket": "x", "region": "sg"}, 401, "bad_server_key")
	long := map[string]string{"provider": "google_play_games", "token": strings.Repeat("a", proofLimit), "platform": "android"}
	call("POST", "/v1/login", "", long, 400, "bad_request")

	api.Google, api.UnityAccounts = nil, nil // belum diatur di .env
	login("google_play_games", "kode-"+g1, "android", 503, "provider_unavailable")
	link(a1, "unity", "token-"+u1, "", 503, "provider_unavailable")

	for _, secret := range []string{a1, i1, key, "kode-" + g1, "token-" + u1, serverKey} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("rahasia %q tertulis di log", secret)
		}
	}
}
