package unityauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

type fakeUnity struct {
	*httptest.Server
	hits atomic.Int32
	down atomic.Bool
	keys sync.Map // kid -> *rsa.PrivateKey
}

func newFakeUnity(t *testing.T) *fakeUnity {
	f := &fakeUnity{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.hits.Add(1)
		if f.down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var keys []map[string]string
		f.keys.Range(func(kid, key any) bool {
			pub := key.(*rsa.PrivateKey).PublicKey
			keys = append(keys, map[string]string{"use": "sig", "kty": "RSA", "alg": "RS256", "kid": kid.(string),
				"n": b64.EncodeToString(pub.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(pub.E)).Bytes())})
			return true
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeUnity) addKey(t *testing.T, kid string) *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.keys.Store(kid, key)
	return key
}

func sign(key *rsa.PrivateKey, header, payload map[string]any) string {
	h, _ := json.Marshal(header)
	p, _ := json.Marshal(payload)
	body := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	sum := sha256.Sum256([]byte(body))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return body + "." + b64.EncodeToString(sig)
}

func TestVerify(t *testing.T) {
	unity := newFakeUnity(t)
	key := unity.addKey(t, "k1")
	stranger, _ := rsa.GenerateKey(rand.Reader, 2048)

	now := time.Unix(1_800_000_000, 0)
	v := New("proj", "env-dev")
	v.URL, v.Now = unity.URL, func() time.Time { return now }

	header := map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"}
	payload := func(change map[string]any) map[string]any {
		p := map[string]any{"iss": Issuer, "sub": "player-1", "project_id": "proj",
			"aud": []string{"idd:x", "envName:development", "envId:env-dev", "upid:proj"},
			"exp": now.Add(time.Hour).Unix(), "nbf": now.Unix(), "iat": now.Unix()}
		for k, val := range change {
			if val == nil {
				delete(p, k)
			} else {
				p[k] = val
			}
		}
		return p
	}
	good := sign(key, header, payload(nil))
	parts := strings.Split(good, ".")
	forged, _ := json.Marshal(payload(map[string]any{"sub": "korban"}))

	cases := map[string]struct {
		token string
		ok    bool
	}{
		"sah":                           {good, true},
		"baru lewat, masih ditoleransi": {sign(key, header, payload(map[string]any{"exp": now.Add(-10 * time.Second).Unix()})), true},
		"tanpa nbf":                     {sign(key, header, payload(map[string]any{"nbf": nil})), true},
		"kosong":                        {"", false},
		"bukan jwt":                     {"abc", false},
		"terlalu panjang":               {strings.Repeat("a", maxTokenLength+1), false},
		"isi diganti":                   {parts[0] + "." + b64.EncodeToString(forged) + "." + parts[2], false},
		"ditandatangani orang lain":     {sign(stranger, header, payload(nil)), false},
		"alg none":                      {b64.EncodeToString([]byte(`{"alg":"none","kid":"k1"}`)) + "." + parts[1] + ".", false},
		"alg HS256":                     {sign(key, map[string]any{"alg": "HS256", "kid": "k1"}, payload(nil)), false},
		"kedaluwarsa":                   {sign(key, header, payload(map[string]any{"exp": now.Add(-time.Minute).Unix()})), false},
		"tanpa exp":                     {sign(key, header, payload(map[string]any{"exp": nil})), false},
		"belum berlaku":                 {sign(key, header, payload(map[string]any{"nbf": now.Add(time.Minute).Unix()})), false},
		"project lain":                  {sign(key, header, payload(map[string]any{"project_id": "lain"})), false},
		"environment lain":              {sign(key, header, payload(map[string]any{"aud": []string{"envId:env-prod"}})), false},
		"penerbit lain":                 {sign(key, header, payload(map[string]any{"iss": "https://contoh.test"})), false},
		"tanpa sub":                     {sign(key, header, payload(map[string]any{"sub": ""})), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			id, err := v.Verify(context.Background(), c.token)
			if c.ok && (err != nil || id != "player-1") {
				t.Fatalf("harusnya sah: id=%q err=%v", id, err)
			}
			if !c.ok && !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("harusnya ErrInvalidToken: id=%q err=%v", id, err)
			}
		})
	}
	if n := unity.hits.Load(); n != 1 {
		t.Fatalf("JWKS diambil %d kali, harusnya 1", n)
	}
}

func TestKeyRotationAndOutage(t *testing.T) {
	unity := newFakeUnity(t)
	oldKey := unity.addKey(t, "lama")
	now := time.Unix(1_800_000_000, 0)
	v := New("proj", "env")
	v.URL, v.Now = unity.URL, func() time.Time { return now }
	token := func(kid string, key *rsa.PrivateKey) string {
		return sign(key, map[string]any{"alg": "RS256", "kid": kid}, map[string]any{"iss": Issuer, "sub": "p",
			"project_id": "proj", "aud": []string{"envId:env"}, "exp": now.Add(time.Hour).Unix()})
	}
	check := func(want error, kid string, key *rsa.PrivateKey) {
		t.Helper()
		if _, err := v.Verify(context.Background(), token(kid, key)); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Fatalf("kid %s: dapat %v, harusnya %v", kid, err, want)
		}
	}

	unity.down.Store(true)
	check(ErrKeysUnavailable, "lama", oldKey) // API baru menyala saat Unity sedang gangguan
	check(ErrKeysUnavailable, "lama", oldKey) // percobaan berikutnya ditahan, tetap bukan salah pemain
	unity.down.Store(false)
	now = now.Add(keysMinInterval)
	check(nil, "lama", oldKey)

	// Unity menambah kunci baru: diambil ulang saat kid yang belum dikenal muncul.
	newKey := unity.addKey(t, "baru")
	check(ErrInvalidToken, "baru", newKey) // baru saja diambil, jadi belum boleh mengambil lagi
	now = now.Add(keysMinInterval)
	check(nil, "baru", newKey)

	// Gangguan setelah kunci kedaluwarsa: kunci lama tetap dipakai.
	unity.down.Store(true)
	now = now.Add(keysMaxAge + time.Minute)
	check(nil, "lama", oldKey)

	// kid acak bertubi-tubi tidak boleh menjadi banjir permintaan ke Unity.
	unity.down.Store(false)
	now = now.Add(keysMinInterval)
	before := unity.hits.Load()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = v.Verify(context.Background(), token(fmt.Sprint("acak", i), oldKey))
		}()
	}
	wg.Wait()
	if n := unity.hits.Load() - before; n > 1 {
		t.Fatalf("JWKS diambil %d kali untuk kid acak", n)
	}
}
