package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func hash(s string) [32]byte { return sha256.Sum256([]byte(s)) }

// helper yang berbeda untuk tiap penyimpanan
type backend struct {
	Store
	ban  func(player string, banned bool)
	hero func(player, region string, c Character)
}

// Aturan yang sama diuji pada kedua penyimpanan, supaya mode tanpa database tidak menipu.
func TestStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		m := NewMemory()
		testWorld(t,m)
		testRules(t, backend{m, m.SetBanned, m.AddCharacter})
		testAccounts(t, backend{m, m.SetBanned, m.AddCharacter})
	})
	t.Run("postgres", func(t *testing.T) {
		url := os.Getenv("AZ_TEST_DATABASE_URL")
		if url == "" {
			t.Skip("AZ_TEST_DATABASE_URL kosong")
		}
		ctx := context.Background()
		admin, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := admin.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		exec(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)

		// Beberapa instance API menyala bersamaan di database kosong.
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				p, err := OpenPostgres(ctx, url)
				if err != nil {
					t.Error(err)
					return
				}
				p.Close()
			}()
		}
		wg.Wait()

		p, err := OpenPostgres(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		b := backend{p,
			func(player string, banned bool) {
				until := "-infinity"
				if banned {
					until = "infinity"
				}
				exec(`UPDATE players SET banned_until = $2::text::timestamptz WHERE id = $1`, player, until)
			},
			func(player, region string, c Character) {
				exec(`INSERT INTO characters (id, player_id, region_id, name, class_id, level, map_id) VALUES ($1::text::uuid,$2,$3,$4,$5,$6,$7)`,
					c.ID, player, region, c.Name, c.ClassID, c.Level, c.MapID)
			}}
		testWorld(t,b)
		testRules(t, b)
		testAccounts(t, b)
		if _, err := admin.Exec(ctx, `INSERT INTO characters (player_id, region_id, name, class_id, map_id) VALUES ('p1','us','KAEL','HERO_001','MAP_001')`); err == nil {
			t.Fatal("nama yang hanya beda huruf besar harusnya ditolak")
		}
	})
}

func testRules(t *testing.T, s backend) {
	ctx := context.Background()
	issue := func(player, ticket string, ttl time.Duration, want error) {
		t.Helper()
		if err := s.IssueTicket(ctx, player, hash(ticket), ttl); !errors.Is(err, want) {
			t.Fatalf("IssueTicket(%s): %v, harusnya %v", player, err, want)
		}
	}
	redeem := func(ticket, wantPlayer string, want error) []Character {
		t.Helper()
		player, chars, err := s.RedeemTicket(ctx, hash(ticket), "sg")
		if !errors.Is(err, want) || player != wantPlayer {
			t.Fatalf("RedeemTicket(%s): %q %v, harusnya %q %v", ticket, player, err, wantPlayer, want)
		}
		return chars
	}

	issue("p1", "a", time.Minute, nil)
	if chars := redeem("a", "p1", nil); chars == nil || len(chars) != 0 {
		t.Fatalf("pemain baru harus mendapat daftar kosong, bukan %v", chars)
	}
	redeem("a", "", ErrTicketInvalid) // dipakai dua kali
	redeem("ngawur", "", ErrTicketInvalid)

	issue("p1", "b", time.Minute, nil)
	issue("p1", "c", time.Minute, nil)
	redeem("b", "", ErrTicketInvalid) // digantikan tiket yang lebih baru
	redeem("c", "p1", nil)

	issue("p1", "d", 30*time.Millisecond, nil)
	time.Sleep(60 * time.Millisecond)
	redeem("d", "", ErrTicketInvalid)

	kael := Character{ID: "6f1b1a52-6a3c-4a55-9a8e-0d6a0c2f3b11", Name: "Kael", ClassID: "HERO_001", Level: 7, MapID: "MAP_001"}
	s.hero("p1", "sg", kael)
	issue("p1", "e", time.Minute, nil)
	if chars := redeem("e", "p1", nil); len(chars) != 1 || chars[0] != kael {
		t.Fatalf("karakter: %+v", chars)
	}
	issue("p2", "f", time.Minute, nil)
	if chars := redeem("f", "p2", nil); len(chars) != 0 {
		t.Fatalf("p2 melihat karakter p1: %+v", chars)
	}

	create := func(player, name, class string, want error) Character {
		t.Helper()
		c, err := s.CreateCharacter(ctx, player, NewCharacter{"sg", name, class, "MAP_001", 3})
		if !errors.Is(err, want) {
			t.Fatalf("CreateCharacter(%s,%s): %v, harusnya %v", player, name, err, want)
		}
		return c
	}
	create("hantu", "Hantu", "HERO_002", ErrUnknownPlayer)
	create("p2", "kAEL", "HERO_002", ErrNameTaken) // nama p1, hanya beda huruf besar
	made := create("p2", "Rin", "HERO_009", nil)
	if made.ID == "" || made.Level != 1 || made.Name != "Rin" || made.ClassID != "HERO_009" || made.MapID != "MAP_001" {
		t.Fatalf("karakter baru: %+v", made)
	}
	if again := create("p2", "Rin", "HERO_009", nil); again != made {
		t.Fatalf("permintaan ulang membuat karakter lain: %+v", again)
	}
	create("p2", "Rin", "HERO_001", ErrNameTaken) // nama milik sendiri pun hanya untuk satu karakter
	if _, err := s.CreateCharacter(ctx, "p2", NewCharacter{"sg", "Rina", "HERO_009", "MAP_001", 1}); !errors.Is(err, ErrSlotsFull) {
		t.Fatalf("batas 1 slot: %v", err)
	}
	second := create("p2", "Rina", "HERO_009", nil)
	third := create("p2", "Rino", "HERO_009", nil)
	create("p2", "Rini", "HERO_009", ErrSlotsFull)
	if again := create("p2", "Rina", "HERO_009", nil); again != second {
		t.Fatalf("permintaan ulang saat slot penuh: %+v", again)
	}
	issue("p2", "f2", time.Minute, nil)
	if chars := redeem("f2", "p2", nil); !slices.Equal(chars, []Character{made, second, third}) {
		t.Fatalf("setelah login lagi: %+v", chars)
	}

	remove := func(player, id string, want error) {
		t.Helper()
		if err := s.DeleteCharacter(ctx, player, id); !errors.Is(err, want) {
			t.Fatalf("DeleteCharacter(%s,%s): %v, harusnya %v", player, id, err, want)
		}
	}
	remove("p1", second.ID, ErrNoCharacter) // karakter orang lain
	remove("p2", "00000000-0000-4000-8000-000000000000", ErrNoCharacter)
	remove("p2", second.ID, nil)
	remove("p2", second.ID, nil)            // jawaban pertama hilang, diulang
	remove("p1", second.ID, ErrNoCharacter) // tetap bukan miliknya
	issue("p2", "f3", time.Minute, nil)
	if chars := redeem("f3", "p2", nil); !slices.Equal(chars, []Character{made, third}) {
		t.Fatalf("setelah menghapus: %+v", chars)
	}
	issue("p3", "p3", time.Minute, nil)
	create("p3", "rina", "HERO_001", nil) // nama yang dilepas bisa dipakai orang lain
	create("p2", "Rina", "HERO_009", ErrNameTaken)
	reborn := create("p2", "Rini", "HERO_009", nil) // slotnya kosong lagi
	remove("p2", reborn.ID, nil)
	if again := create("p2", "Rini", "HERO_009", nil); again.ID == reborn.ID {
		t.Fatal("karakter yang dihapus hidup lagi")
	}

	// Region: karakternya terpisah, namanya tetap satu untuk seluruh game.
	regions := func(player string, want ...string) {
		t.Helper()
		got, err := s.Regions(ctx, player)
		if err != nil || got == nil {
			t.Fatalf("Regions(%s): %v %v", player, got, err)
		}
		var seen []string
		for _, r := range got {
			seen = append(seen, fmt.Sprintf("%s:%d", r.ID, r.Characters))
		}
		if !slices.Equal(seen, want) {
			t.Fatalf("Regions(%s): %v, harusnya %v", player, seen, want)
		}
	}
	enter := func(player, id, region string, want error) {
		t.Helper()
		if err := s.EnterWorld(ctx, player, id, region); !errors.Is(err, want) {
			t.Fatalf("EnterWorld(%s,%s,%s): %v, harusnya %v", player, id, region, err, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
	regions("belum-pernah-login")
	regions("p2", "sg:3")
	if _, err := s.CreateCharacter(ctx, "p2", NewCharacter{"us", "Rin", "HERO_009", "MAP_001", 3}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("nama yang sama di region lain: %v", err)
	}
	abroad, err := s.CreateCharacter(ctx, "p2", NewCharacter{"us", "Rinus", "HERO_009", "MAP_001", 3}) // slot sg sudah penuh
	if err != nil {
		t.Fatal(err)
	}
	enter("p2", made.ID, "sg", nil)
	regions("p2", "sg:3", "us:1")
	enter("p2", abroad.ID, "us", nil)
	regions("p2", "us:1", "sg:3") // yang terakhir dimainkan lebih dulu
	enter("p2", abroad.ID, "sg", ErrNoCharacter)
	enter("p1", abroad.ID, "us", ErrNoCharacter)
	enter("p2", second.ID, "sg", ErrNoCharacter) // sudah dihapus
	issue("p2", "f4", time.Minute, nil)
	if _, chars, _ := s.RedeemTicket(ctx, hash("f4"), "us"); !slices.Equal(chars, []Character{abroad}) {
		t.Fatalf("karakter di us: %+v", chars)
	}

	// Dua belas pemain berebut satu nama, masing-masing dari dua perangkat: tepat satu pemain yang dapat.
	var winners sync.Map
	var race sync.WaitGroup
	for i := range 12 {
		player := "rebut" + string(rune('A'+i))
		issue(player, player, time.Minute, nil)
		for range 2 {
			race.Add(1)
			go func() {
				defer race.Done()
				_, err := s.CreateCharacter(ctx, player, NewCharacter{"sg", "Rebutan", "HERO_003", "MAP_001", 3})
				if err == nil {
					winners.Store(player, true)
				} else if !errors.Is(err, ErrNameTaken) {
					t.Error(err)
				}
			}()
		}
	}
	race.Wait()
	count := 0
	winners.Range(func(any, any) bool { count++; return true })
	if count != 1 {
		t.Fatalf("%d pemain mendapat nama yang sama", count)
	}

	// Satu pemain, delapan nama berbeda bersamaan: tepat sebanyak slotnya.
	issue("ganda", "ganda", time.Minute, nil)
	var madeCount atomic.Int32
	for i := range 8 {
		race.Add(1)
		go func() {
			defer race.Done()
			_, err := s.CreateCharacter(ctx, "ganda", NewCharacter{"sg", "Ganda" + string(rune('A'+i)), "HERO_003", "MAP_001", 3})
			if err == nil {
				madeCount.Add(1)
			} else if !errors.Is(err, ErrSlotsFull) {
				t.Error(err)
			}
		}()
	}
	race.Wait()
	if madeCount.Load() != 3 {
		t.Fatalf("%d karakter untuk 3 slot", madeCount.Load())
	}

	// Menghapus dan membuat bersamaan tidak pernah melewati jumlah slot.
	issue("campur", "campur", time.Minute, nil)
	for i := range 40 {
		race.Add(1)
		go func() {
			defer race.Done()
			c, err := s.CreateCharacter(ctx, "campur", NewCharacter{"sg", "Campur" + string(rune('A'+i%26)) + string(rune('A'+i/26)), "HERO_003", "MAP_001", 3})
			if err != nil {
				if !errors.Is(err, ErrSlotsFull) {
					t.Error(err)
				}
				return
			}
			if i%2 == 0 {
				if err := s.DeleteCharacter(ctx, "campur", c.ID); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	race.Wait()
	issue("campur", "campur2", time.Minute, nil)
	if chars := redeem("campur2", "campur", nil); len(chars) > 3 {
		t.Fatalf("%d karakter di 3 slot", len(chars))
	}

	issue("p1", "g", time.Minute, nil)
	s.ban("p1", true) // diblokir setelah tiketnya terbit
	redeem("g", "", ErrBanned)
	issue("p1", "h", time.Minute, ErrBanned)
	redeem("h", "", ErrTicketInvalid)
	if _, err := s.Regions(ctx, "p1"); !errors.Is(err, ErrBanned) {
		t.Fatalf("Regions saat diblokir: %v", err)
	}
	s.ban("p1", false)

	// Tiket yang sama ditukar serentak: tepat satu yang berhasil.
	for round := range 20 {
		ticket := "race" + string(rune('A'+round))
		issue("p1", ticket, time.Minute, nil)
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, _, err := s.RedeemTicket(ctx, hash(ticket), "sg"); err == nil {
					wins.Add(1)
				} else if !errors.Is(err, ErrTicketInvalid) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("ronde %d: %d pemenang", round, wins.Load())
		}
	}

	// Login serentak dari akun yang sama, termasuk akun yang belum pernah ada.
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.IssueTicket(ctx, "baru", hash("m"+string(rune('A'+i))), time.Minute); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	valid := 0
	for i := range 16 {
		if _, _, err := s.RedeemTicket(ctx, hash("m"+string(rune('A'+i))), "sg"); err == nil {
			valid++
		}
	}
	if valid != 1 {
		t.Fatalf("%d tiket aktif untuk satu pemain", valid)
	}
}
