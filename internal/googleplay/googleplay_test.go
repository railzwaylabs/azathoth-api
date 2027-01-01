package googleplay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlayer(t *testing.T) {
	unexpected := func(_ http.ResponseWriter, r *http.Request) { t.Errorf("%s harusnya tidak dipanggil", r.URL.Path) }
	ask := func(code string, exchange, player http.HandlerFunc) (Player, error) {
		if player == nil {
			player = unexpected
		}
		mux := http.NewServeMux()
		mux.HandleFunc("POST /token", exchange)
		mux.HandleFunc("GET /me", player)
		server := httptest.NewServer(mux)
		defer server.Close()
		c := &Client{"client-web", "rahasia-web", server.URL + "/token", server.URL + "/me", &http.Client{Timeout: 300 * time.Millisecond}}
		return c.Player(context.Background(), code)
	}

	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	good := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_, hasRedirect := r.PostForm["redirect_uri"]
		if r.PostForm.Get("code") != "4/kode+hp" || r.PostForm.Get("client_id") != "client-web" || r.PostForm.Get("client_secret") != "rahasia-web" ||
			r.PostForm.Get("grant_type") != "authorization_code" || !hasRedirect || r.PostForm.Get("redirect_uri") != "" {
			t.Errorf("permintaan ke Google: %v", r.PostForm)
		}
		reply(200, `{"access_token":"at-1","expires_in":3599,"scope":"https://www.googleapis.com/auth/games_lite","token_type":"Bearer"}`)(w, r)
	}
	profile := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer at-1" {
				t.Errorf("Authorization: %q", r.Header.Get("Authorization"))
			}
			reply(200, body)(w, r)
		}
	}
	const me = `{"kind":"games#player","playerId":"a_123","displayName":"Taufik","avatarImageUrl":"https://lh3.googleusercontent.com/x","gamePlayerId":"g_9"}`

	if got, err := ask("4/kode+hp", good, profile(me)); err != nil || got != (Player{"a_123", "Taufik", "https://lh3.googleusercontent.com/x"}) {
		t.Fatalf("%+v %v", got, err)
	}
	odd := profile(`{"playerId":"a_123","displayName":"` + strings.Repeat("é", 90) + `","avatarImageUrl":"javascript:alert(1)"}`)
	if got, err := ask("4/kode+hp", good, odd); err != nil || got.Avatar != "" || got.Name != strings.Repeat("é", 64) {
		t.Fatalf("%+v %v", got, err)
	}

	for name, x := range map[string]struct {
		exchange, player http.HandlerFunc
		want             error
	}{
		"kode sudah dipakai":    {reply(400, `{"error":"invalid_grant","error_description":"Malformed auth code."}`), nil, ErrInvalidCode},
		"client secret salah":   {reply(401, `{"error":"invalid_client"}`), nil, ErrUnavailable},
		"Google rusak":          {reply(500, `<html>rusak</html>`), nil, ErrUnavailable},
		"tanpa access token":    {reply(200, `{}`), nil, ErrUnavailable},
		"jawaban bukan JSON":    {reply(200, `ok`), nil, ErrUnavailable},
		"Google lambat":         {func(http.ResponseWriter, *http.Request) { time.Sleep(500 * time.Millisecond) }, nil, ErrUnavailable},
		"Games API belum aktif": {good, reply(403, `{"error":{"code":403,"status":"PERMISSION_DENIED"}}`), ErrUnavailable},
		"profil tanpa ID":       {good, reply(200, `{"displayName":"x"}`), ErrUnavailable},
	} {
		_, err := ask("4/kode+hp", x.exchange, x.player)
		if !errors.Is(err, x.want) {
			t.Errorf("%s: %v, harusnya %v", name, err, x.want)
		}
		if err != nil && (strings.Contains(err.Error(), "rahasia-web") || strings.Contains(err.Error(), "4/kode")) {
			t.Errorf("%s: rahasia ikut tertulis: %v", name, err)
		}
	}
	for _, code := range []string{"", strings.Repeat("a", maxCodeLength+1)} {
		if _, err := ask(code, unexpected, nil); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("kode %d huruf: %v", len(code), err)
		}
	}
}

func TestLoad(t *testing.T) {
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "client.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	c, err := Load(write(`{"web":{"client_id":"id-1","project_id":"p","client_secret":"s-1"}}`))
	if err != nil || c.ID != "id-1" || c.Secret != "s-1" || c.TokenURL != TokenURL || c.PlayerURL != PlayerURL {
		t.Fatalf("%+v %v", c, err)
	}
	for _, body := range []string{`{"installed":{"client_id":"id-1"}}`, `{"web":{"client_id":"id-1"}}`, `rahasia bocor`} {
		if _, err := Load(write(body)); err == nil || strings.Contains(err.Error(), "bocor") {
			t.Errorf("%s: %v", body, err)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "tidak-ada.json")); err == nil {
		t.Error("berkas yang tidak ada harusnya ditolak")
	}
}
