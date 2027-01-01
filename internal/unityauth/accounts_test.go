package unityauth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestVerifyUnityAccount(t *testing.T) {
	unity := newFakeUnity(t)
	key := unity.addKey(t, "k1")
	now := time.Unix(1_800_000_000, 0)
	v := NewAccounts("client-kita")
	if v.URL != "https://player-login.unity.com/.well-known/jwks.json" {
		t.Fatal(v.URL)
	}
	v.URL, v.Now = unity.URL, func() time.Time { return now }

	token := func(change map[string]any) string {
		p := map[string]any{"iss": AccountsIssuer, "sub": "akun-1", "aud": []string{"client-kita"}, "email": "x@contoh.test",
			"exp": now.Add(time.Hour).Unix(), "iat": now.Unix()}
		for k, val := range change {
			p[k] = val
		}
		return sign(key, map[string]any{"alg": "RS256", "kid": "k1"}, p)
	}
	for name, c := range map[string]struct {
		change map[string]any
		ok     bool
	}{
		"sah":                      {nil, true},
		"aud satu teks":            {map[string]any{"aud": "client-kita"}, true},
		"sepuluh menit lalu":       {map[string]any{"iat": now.Add(-10 * time.Minute).Unix()}, true},
		"satu jam lalu":            {map[string]any{"iat": now.Add(-time.Hour).Unix()}, false},
		"tanpa iat":                {map[string]any{"iat": 0}, false},
		"dari masa depan":          {map[string]any{"iat": now.Add(5 * time.Minute).Unix()}, false},
		"client game lain":         {map[string]any{"aud": []string{"client-lain"}}, false},
		"aud bukan teks":           {map[string]any{"aud": 5}, false},
		"token Unity Authenticat.": {map[string]any{"iss": Issuer}, false},
		"kedaluwarsa":              {map[string]any{"exp": now.Add(-time.Minute).Unix()}, false},
		"tanpa sub":                {map[string]any{"sub": ""}, false},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := v.Verify(context.Background(), token(c.change))
			if c.ok && (err != nil || id != "akun-1") {
				t.Fatalf("harusnya sah: %q %v", id, err)
			}
			if !c.ok && !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("harusnya ditolak: %q %v", id, err)
			}
		})
	}

	// Dan sebaliknya: ID token Akun Unity tidak diterima sebagai login versi game yang lama.
	old := New("proj", "env")
	old.URL, old.Now = v.URL, v.Now
	if _, err := old.Verify(context.Background(), token(nil)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token tertukar: %v", err)
	}
}
