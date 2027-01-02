// Package store menyimpan pemain, tiket masuk, dan karakter.
package store

import (
	"context"
	"errors"
	"time"
)

var (
	ErrBanned        = errors.New("akun diblokir")
	ErrTicketInvalid = errors.New("tiket tidak dikenal, sudah dipakai, atau kedaluwarsa")
	ErrNameTaken     = errors.New("nama sudah dipakai")
	ErrSlotsFull     = errors.New("slot karakter pemain sudah penuh")
	ErrUnknownPlayer = errors.New("pemain belum pernah login")
	ErrNoCharacter   = errors.New("karakter tidak ada atau milik pemain lain")
)

// Character hanya ringkasan untuk layar masuk. Statistik lengkap dimuat saat karakter masuk dunia.
type Character struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	ClassID string `json:"class_id"`
	Level   int    `json:"level"`
	MapID   string `json:"map_id"`
}

// NewCharacter sudah diperiksa game server dan httpapi sebelum sampai di sini.
type NewCharacter struct {
	Region, Name, ClassID, MapID string
	// Slots: jumlah karakter paling banyak untuk pemain ini di region itu. Angkanya ditentukan game server.
	Slots int
}

// RegionSummary dipakai HP untuk memilih region sebelum tersambung ke game server mana pun.
type RegionSummary struct {
	ID         string    `json:"id"`
	Characters int       `json:"characters"`
	LastPlayed time.Time `json:"-"`
}

type Store interface {
	OpenWorld(context.Context, WorldOwner) (WorldState, error)
	SaveWorld(context.Context, WorldOwner, WorldState) (int64, error)
	CheckpointWorld(context.Context, WorldOwner, WorldCheckpoint) (int64, error)
	// IssueTicket mencatat login lalu menyimpan hash tiket. Tiket lama milik pemain yang sama langsung hangus.
	// Mengembalikan ErrBanned kalau akun sedang diblokir.
	IssueTicket(ctx context.Context, playerID string, ticketHash [32]byte, ttl time.Duration) error
	// RedeemTicket menghanguskan tiket dan mengembalikan pemiliknya. Dari banyak percobaan bersamaan,
	// hanya satu yang berhasil; sisanya mendapat ErrTicketInvalid. Karakternya hanya yang ada di region itu.
	RedeemTicket(ctx context.Context, ticketHash [32]byte, region string) (playerID string, characters []Character, err error)
	// Regions merangkum karakter pemain di semua region, yang terakhir dimainkan lebih dulu. Pemain yang belum
	// pernah login mendapat daftar kosong.
	Regions(ctx context.Context, playerID string) ([]RegionSummary, error)
	// CreateCharacter mengisi satu slot. Jumlahnya tidak pernah melewati c.Slots, walau dua perangkat meminta
	// bersamaan. Permintaan yang diulang persis sama mengembalikan karakter yang sudah jadi, supaya jawaban
	// yang hilang di jalan tidak menghabiskan slot atau membuat nama pemain sendiri dianggap sudah dipakai.
	CreateCharacter(ctx context.Context, playerID string, c NewCharacter) (Character, error)
	// DeleteCharacter mengosongkan slot dan melepas namanya. Aman diulang. Karakter milik pemain lain
	// menjadi ErrNoCharacter, sama seperti karakter yang tidak ada.
	DeleteCharacter(ctx context.Context, playerID, characterID string) error
	// EnterWorld memastikan karakternya masih ada tepat sebelum dimainkan, dan mencatat waktunya. Daftar di game
	// server bisa tertinggal kalau jawaban penghapusan hilang di jalan.
	EnterWorld(ctx context.Context, playerID, characterID, region string) error

	// Login membuka pemain milik akun ini dan mencatat sesinya. Akun yang belum dikenal mendapat pemain baru kalau
	// create, selain itu ErrUnknownIdentity. Dua login pertama yang bersamaan tetap menghasilkan satu pemain.
	Login(ctx context.Context, who Identity, s NewSession, create bool) (playerID string, created bool, err error)
	// Session mengembalikan pemain pemilik sesi dan memperpanjang masa berlakunya.
	Session(ctx context.Context, sessionHash [32]byte, ttl time.Duration) (playerID string, err error)
	Links(ctx context.Context, playerID string) ([]AccountLink, error)
	// Link menautkan akun ke pemain yang sedang bermain. Kalau akun itu milik pemain lain, hasilnya ErrLinkedToOther
	// beserta ringkasan keduanya, dan tidak ada yang berubah. Panggil lagi dengan switchTo = ID pemain itu untuk
	// memindahkan perangkat ini ke sana. Tidak ada pemain atau karakter yang dihapus.
	Link(ctx context.Context, sessionHash [32]byte, who Identity, switchTo string) (LinkResult, error)

	Ping(ctx context.Context) error
	Close()
}

// checkSlots dipakai kedua penyimpanan. done berarti permintaan ini ulangan dan karakternya sudah ada.
func checkSlots(own []Character, c NewCharacter) (made Character, done bool, err error) {
	for _, have := range own {
		if have.Name == c.Name && have.ClassID == c.ClassID {
			return have, true, nil
		}
	}
	if len(own) >= c.Slots {
		return Character{}, false, ErrSlotsFull
	}
	return Character{}, false, nil
}
