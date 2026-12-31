// Package unityauth memeriksa access token Unity Authentication (UGS) tanpa memanggil Unity untuk setiap login:
// kunci publik (JWKS) diambil sekali, disimpan, lalu dipakai untuk memeriksa tanda tangan RS256.
package unityauth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	Issuer  = "https://player-auth.services.api.unity.com"
	JWKSURL = Issuer + "/.well-known/jwks.json"

	keysMaxAge      = 8 * time.Hour    // anjuran dokumentasi Unity
	keysMinInterval = 30 * time.Second // token palsu dengan kid acak tidak boleh membuat kita membanjiri Unity
	clockLeeway     = 30 * time.Second
	maxTokenLength  = 8 << 10
)

var (
	// ErrInvalidToken: token palsu, kedaluwarsa, atau milik project/environment lain.
	ErrInvalidToken = errors.New("token Unity tidak sah")
	// ErrKeysUnavailable: kunci publik Unity tidak bisa diambil. Bukan salah pemain, jadi jangan dibalas 401.
	ErrKeysUnavailable = errors.New("kunci publik Unity tidak tersedia")
)

type Verifier struct {
	ProjectID     string
	EnvironmentID string
	URL           string
	HTTP          *http.Client
	Now           func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time // terakhir berhasil
	triedAt   time.Time // terakhir mencoba
}

func New(projectID, environmentID string) *Verifier {
	return &Verifier{
		ProjectID:     projectID,
		EnvironmentID: environmentID,
		URL:           JWKSURL,
		HTTP:          &http.Client{Timeout: 5 * time.Second},
		Now:           time.Now,
	}
}

type claims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  []string `json:"aud"`
	ProjectID string   `json:"project_id"`
	Expires   int64    `json:"exp"`
	NotBefore int64    `json:"nbf"`
}

// Verify mengembalikan PlayerId pemilik token.
func (v *Verifier) Verify(ctx context.Context, token string) (string, error) {
	if len(token) == 0 || len(token) > maxTokenLength {
		return "", fmt.Errorf("%w: panjang token", ErrInvalidToken)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("%w: bukan JWT", ErrInvalidToken)
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &header); err != nil {
		return "", err
	}
	// Algoritma dikunci. Kalau mengikuti isi header, penyerang bisa memilih "none" atau HS256.
	if header.Alg != "RS256" || header.Kid == "" {
		return "", fmt.Errorf("%w: alg %q", ErrInvalidToken, header.Alg)
	}

	key, err := v.key(ctx, header.Kid)
	if err != nil {
		return "", err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("%w: tanda tangan", ErrInvalidToken)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return "", fmt.Errorf("%w: tanda tangan", ErrInvalidToken)
	}

	// Isi token baru dipercaya setelah tanda tangannya cocok.
	var c claims
	if err := decodePart(parts[1], &c); err != nil {
		return "", err
	}
	now := v.Now()
	switch {
	case c.Issuer != Issuer:
		return "", fmt.Errorf("%w: iss", ErrInvalidToken)
	case c.ProjectID != v.ProjectID:
		return "", fmt.Errorf("%w: project_id", ErrInvalidToken)
	case !slices.Contains(c.Audience, "envId:"+v.EnvironmentID):
		return "", fmt.Errorf("%w: environment", ErrInvalidToken)
	case c.Expires == 0 || now.After(time.Unix(c.Expires, 0).Add(clockLeeway)):
		return "", fmt.Errorf("%w: kedaluwarsa", ErrInvalidToken)
	case c.NotBefore != 0 && now.Before(time.Unix(c.NotBefore, 0).Add(-clockLeeway)):
		return "", fmt.Errorf("%w: belum berlaku", ErrInvalidToken)
	case c.Subject == "" || len(c.Subject) > 64:
		return "", fmt.Errorf("%w: sub", ErrInvalidToken)
	}
	return c.Subject, nil
}

func decodePart(part string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil || json.Unmarshal(raw, into) != nil {
		return fmt.Errorf("%w: format", ErrInvalidToken)
	}
	return nil
}

func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock() // Sekaligus memastikan hanya satu permintaan JWKS berjalan walau banyak pemain login bersamaan.
	defer v.mu.Unlock()

	now := v.Now()
	key, known := v.keys[kid]
	if known && now.Sub(v.fetchedAt) < keysMaxAge {
		return key, nil
	}

	if v.triedAt.IsZero() || now.Sub(v.triedAt) >= keysMinInterval {
		v.triedAt = now
		// Tidak ikut batal bersama satu pemain: hasilnya dipakai semua pemain yang sedang antre.
		keys, err := v.fetch(context.WithoutCancel(ctx))
		if err == nil {
			v.keys, v.fetchedAt = keys, now
			key, known = keys[kid]
		} else if !known {
			return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
		}
		// Gagal menyegarkan tetapi kunci lama masih ada: tetap dipakai, supaya gangguan Unity tidak menutup login.
	}

	if known {
		return key, nil
	}
	if v.triedAt.After(v.fetchedAt) { // Percobaan terakhir gagal, jadi belum tentu token ini palsu.
		return nil, ErrKeysUnavailable
	}
	return nil, fmt.Errorf("%w: kid tidak dikenal", ErrInvalidToken)
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.URL, nil)
	if err != nil {
		return nil, err
	}
	res, err := v.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS status %d", res.StatusCode)
	}

	var set struct {
		Keys []struct{ Kid, Kty, N, E string }
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kty != "RSA" || k.Kid == "" || errN != nil || errE != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS tidak berisi kunci RSA")
	}
	return keys, nil
}
