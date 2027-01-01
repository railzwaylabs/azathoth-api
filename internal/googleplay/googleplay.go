// Package googleplay menukar kode sekali pakai dari Google Play Games di HP dengan akun pemiliknya.
//
//	HP      GamesSignInClient.requestServerSideAccess  --> kode sekali pakai
//	Backend kode + client secret --> oauth2.googleapis.com --> access token --> games/v1/players/me --> ID, nama, avatar
//
// ID pemain selalu dibaca dari Google, tidak pernah dari kiriman HP.
package googleplay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	TokenURL  = "https://oauth2.googleapis.com/token"
	PlayerURL = "https://games.googleapis.com/games/v1/players/me"

	maxCodeLength = 2 << 10
	maxNameRunes  = 64
	maxURLLength  = 1 << 10
)

var (
	// ErrInvalidCode: kodenya palsu, kedaluwarsa, sudah dipakai, atau dibuat untuk game lain.
	ErrInvalidCode = errors.New("kode Google Play Games tidak sah")
	// ErrUnavailable: Google tidak bisa dihubungi atau setelan kita salah. Bukan salah pemain.
	ErrUnavailable = errors.New("Google Play Games tidak tersedia")
)

type Player struct{ ID, Name, Avatar string }

type Client struct {
	ID, Secret          string
	TokenURL, PlayerURL string
	HTTP                *http.Client
}

// Load membaca client_secret_....json bertipe Web yang diunduh dari Google Cloud Console.
func Load(path string) (*Client, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Web struct {
			ID     string `json:"client_id"`
			Secret string `json:"client_secret"`
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("%s bukan JSON yang sah", path) // isinya rahasia, jadi tidak ikut ditulis
	}
	if file.Web.ID == "" || file.Web.Secret == "" {
		return nil, fmt.Errorf("%s bukan client bertipe Web (yang bertipe Android tidak punya secret)", path)
	}
	return &Client{file.Web.ID, file.Web.Secret, TokenURL, PlayerURL, &http.Client{Timeout: 8 * time.Second}}, nil
}

// Player memeriksa kode ke Google. Setiap kode hanya bisa dipakai satu kali.
func (c *Client) Player(ctx context.Context, code string) (Player, error) {
	if code == "" || len(code) > maxCodeLength {
		return Player{}, fmt.Errorf("%w: panjang kode", ErrInvalidCode)
	}
	token, err := c.exchange(ctx, code)
	if err != nil {
		return Player{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.PlayerURL, nil)
	if err != nil {
		return Player{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var body struct{ PlayerID, DisplayName, AvatarImageURL string }
	status, err := c.do(req, &body)
	if err != nil {
		return Player{}, err
	}
	if status != http.StatusOK || body.PlayerID == "" || len(body.PlayerID) > 128 {
		return Player{}, fmt.Errorf("%w: players/me status %d", ErrUnavailable, status)
	}
	if !strings.HasPrefix(body.AvatarImageURL, "https://") || len(body.AvatarImageURL) > maxURLLength {
		body.AvatarImageURL = ""
	}
	return Player{body.PlayerID, shorten(body.DisplayName), body.AvatarImageURL}, nil
}

func (c *Client) exchange(ctx context.Context, code string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {c.ID}, "client_secret": {c.Secret},
		"redirect_uri": {""}} // Kode dari Play Games tidak lewat browser, jadi alamat baliknya memang kosong.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var body struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	status, err := c.do(req, &body)
	switch {
	case err != nil:
		return "", err
	case status == http.StatusOK && body.AccessToken != "":
		return body.AccessToken, nil
	case status == http.StatusBadRequest && body.Error == "invalid_grant":
		return "", ErrInvalidCode
	}
	// Misalnya invalid_client: client secret salah atau sudah diganti.
	return "", fmt.Errorf("%w: penukaran kode status %d %s", ErrUnavailable, status, shorten(body.Error))
}

func (c *Client) do(req *http.Request, into any) (int, error) {
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	// Halaman galat dari proxy bukan JSON. Kode statusnya sudah cukup untuk memutuskan.
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into)
	if err != nil && res.StatusCode == http.StatusOK {
		return 0, fmt.Errorf("%w: jawaban tidak terbaca", ErrUnavailable)
	}
	return res.StatusCode, nil
}

func shorten(s string) string {
	if utf8.RuneCountInString(s) > maxNameRunes {
		s = string([]rune(s)[:maxNameRunes])
	}
	return s
}
