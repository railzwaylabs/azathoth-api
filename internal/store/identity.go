package store

import (
	"crypto/rand"
	"errors"
	"math/big"
	"time"
)

// Penyedia akun di luar game.
const (
	ProviderGoogle = "google_play_games"
	ProviderApple  = "apple_game_center"
	ProviderUnity  = "unity" // kunci antar platform, hanya untuk ditautkan
	ProviderGuest  = "guest" // cadangan kalau tidak ada akun platform
)

// maxSessions: perangkat aktif paling banyak per pemain. Yang paling lama tidak dipakai dikeluarkan.
const maxSessions = 5

var (
	ErrUnknownIdentity    = errors.New("akun ini belum punya pemain")
	ErrSessionInvalid     = errors.New("sesi tidak dikenal atau kedaluwarsa")
	ErrLinkedToOther      = errors.New("akun itu milik pemain lain")
	ErrAlreadyLinked      = errors.New("pemain ini sudah punya Akun Unity lain")
	ErrOtherAccountBanned = errors.New("pemain tujuan sedang diblokir")
)

// Identity adalah akun di luar game yang SUDAH diperiksa ke penyedianya. Jangan diisi dari kiriman HP begitu saja.
type Identity struct {
	Provider, ExternalID string
	Name, Avatar         string // boleh kosong
}

// onDevice: akun yang melekat di perangkat, jadi bisa dipakai login lagi tanpa bertanya ke pemain.
func (i Identity) onDevice() bool { return i.Provider != ProviderUnity }

func (i Identity) key() string { return i.Provider + ":" + i.ExternalID }

// NewSession: Hash dari session_id yang akan diberikan ke HP.
type NewSession struct {
	Hash                 [32]byte
	TTL                  time.Duration
	Platform, AppVersion string
}

// AccountLink ditampilkan di Pengaturan > Akun. Kunci tamu tidak termasuk.
type AccountLink struct {
	Provider string `json:"provider"`
	Name     string `json:"name,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
}

// AccountSummary supaya pemain mengenali akunnya sebelum pindah. Level tidak disertakan karena server belum
// menyimpannya; angka 1 di kotak konfirmasi hanya akan membuat pemain takut.
type AccountSummary struct {
	PlayerID   string          `json:"player_id"`
	Characters []CharacterName `json:"characters"`
}

type CharacterName struct {
	Name    string `json:"name"`
	ClassID string `json:"class_id"`
	Region  string `json:"region"`
}

// LinkResult. Current dan Other hanya terisi bersama ErrLinkedToOther.
type LinkResult struct {
	PlayerID       string
	Switched       bool
	Current, Other AccountSummary
}

// newPlayerID: sembilan angka, mudah dibacakan ke layanan pelanggan. Bukan rahasia dan bukan tanda masuk.
// Penyimpanan wajib mencoba lagi kalau angkanya sudah terpakai.
func newPlayerID() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900_000_000))
	if err != nil {
		panic(err) // crypto/rand tidak pernah gagal di sistem yang didukung Go
	}
	return n.Add(n, big.NewInt(100_000_000)).String()
}
