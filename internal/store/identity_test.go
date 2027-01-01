package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"
)

func google(id string) Identity {
	return Identity{Provider: ProviderGoogle, ExternalID: id, Name: "Nama " + id}
}
func unity(id string) Identity { return Identity{Provider: ProviderUnity, ExternalID: id} }
func guest(id string) Identity { return Identity{Provider: ProviderGuest, ExternalID: id} }

// testAccounts: aturan akun platform, sesi, dan Akun Unity, sama untuk kedua penyimpanan.
func testAccounts(t *testing.T, s backend) {
	ctx := context.Background()
	const ttl = time.Hour
	sessions := 0
	newSession := func() (string, NewSession) {
		sessions++
		id := fmt.Sprintf("sesi-%d", sessions)
		return id, NewSession{Hash: hash(id), TTL: ttl, Platform: "android", AppVersion: "1.0"}
	}
	login := func(who Identity) (player, session string) {
		t.Helper()
		session, row := newSession()
		player, _, err := s.Login(ctx, who, row, true)
		if err != nil {
			t.Fatalf("Login(%s): %v", who.key(), err)
		}
		return player, session
	}
	whose := func(session, want string) {
		t.Helper()
		got, err := s.Session(ctx, hash(session), ttl)
		if err != nil || got != want {
			t.Fatalf("Session(%s): %q %v, harusnya %q", session, got, err, want)
		}
	}
	link := func(session string, who Identity, switchTo string, want error) LinkResult {
		t.Helper()
		got, err := s.Link(ctx, hash(session), who, switchTo)
		if !errors.Is(err, want) {
			t.Fatalf("Link(%s,%s,%q): %v, harusnya %v", session, who.key(), switchTo, err, want)
		}
		return got
	}
	links := func(player string, want ...string) {
		t.Helper()
		got, err := s.Links(ctx, player)
		if err != nil || got == nil {
			t.Fatalf("Links(%s): %v %v", player, got, err)
		}
		var seen []string
		for _, l := range got {
			seen = append(seen, l.Provider+"/"+l.Name)
		}
		if !slices.Equal(seen, want) {
			t.Fatalf("Links(%s): %v, harusnya %v", player, seen, want)
		}
	}
	hero := func(player, name string) {
		t.Helper()
		if _, err := s.CreateCharacter(ctx, player, NewCharacter{"sg", name, "HERO_001", "MAP_001", 3}); err != nil {
			t.Fatal(err)
		}
	}

	// Pemain baru, lalu game dibuka lagi: pemain yang sama.
	p1, a1 := login(google("G1"))
	if !regexp.MustCompile(`^[1-9][0-9]{8}$`).MatchString(p1) {
		t.Fatalf("PlayerId %q bukan sembilan angka", p1)
	}
	again, a2 := login(google("G1"))
	if again != p1 {
		t.Fatalf("akun Google yang sama membuka pemain lain: %s dan %s", p1, again)
	}
	whose(a1, p1) // dua perangkat dengan akun Google yang sama
	whose(a2, p1)
	if other, _ := login(google("G9")); other == p1 {
		t.Fatal("akun Google lain membuka pemain yang sama")
	}
	links(p1, "google_play_games/Nama G1")
	if _, err := s.Session(ctx, hash("ngawur"), ttl); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("sesi karangan: %v", err)
	}
	if _, _, err := s.Login(ctx, guest("kunci-karangan"), NewSession{Hash: hash("x"), TTL: ttl, Platform: "editor"}, false); !errors.Is(err, ErrUnknownIdentity) {
		t.Fatalf("kunci tamu karangan: %v", err)
	}
	if _, err := s.Links(ctx, "tidak-ada"); err != nil {
		t.Fatal(err)
	}

	// Sesi habis sendiri, dan diperpanjang selama dipakai.
	short, row := newSession()
	row.TTL = 40 * time.Millisecond
	if _, _, err := s.Login(ctx, google("G1"), row, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, hash(short), 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := s.Session(ctx, hash(short), 20*time.Millisecond); err != nil {
		t.Fatalf("sesi yang dipakai harusnya diperpanjang: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := s.Session(ctx, hash(short), ttl); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("sesi kedaluwarsa: %v", err)
	}
	link(short, unity("U-basi"), "", ErrSessionInvalid)

	// ---- Android ke iPhone. Android: G1, karakter Astra, Akun Unity U1.
	hero(p1, "Astra")
	if got := link(a1, unity("U1"), "", nil); got.PlayerID != p1 || got.Switched {
		t.Fatalf("menautkan: %+v", got)
	}
	link(a1, unity("U1"), "", nil) // jawaban pertama hilang, diulang
	link(a2, unity("U1"), p1, nil) // switch_to ke diri sendiri tidak mengubah apa pun
	link(a1, unity("U2"), "", ErrAlreadyLinked)
	links(p1, "google_play_games/Nama G1", "unity/")

	// iPhone masuk sebagai tamu, terpaksa membuat karakter dulu untuk sampai ke Pengaturan.
	p2, i1 := login(guest("T1"))
	hero(p2, "Bima")
	got := link(i1, unity("U1"), "", ErrLinkedToOther)
	want := LinkResult{PlayerID: p1, Current: AccountSummary{p2, []CharacterName{{"Bima", "HERO_001", "sg"}}},
		Other: AccountSummary{p1, []CharacterName{{"Astra", "HERO_001", "sg"}}}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ringkasan: %+v, harusnya %+v", got, want)
	}
	whose(i1, p2) // sebelum setuju, tidak ada yang berubah
	link(i1, unity("U1"), p2, ErrLinkedToOther)
	link(i1, unity("U1"), "123", ErrLinkedToOther)
	if got := link(i1, unity("U1"), p1, nil); got.PlayerID != p1 || !got.Switched {
		t.Fatalf("pindah: %+v", got)
	}
	whose(i1, p1)
	whose(a1, p1) // Android tetap masuk
	if got := link(i1, unity("U1"), p1, nil); got.Switched {
		t.Fatal("diulang setelah pindah harusnya tidak memindahkan lagi")
	}
	if again, _ := login(guest("T1")); again != p1 { // iPhone dibuka lagi setelah sesinya habis
		t.Fatalf("iPhone kembali ke pemain lama %s", again)
	}
	links(p1, "google_play_games/Nama G1", "unity/") // milik p1 tidak berubah
	links(p2)
	issue := func(player string) []Character {
		t.Helper()
		if err := s.IssueTicket(ctx, player, hash("tiket-"+player), time.Minute); err != nil {
			t.Fatal(err)
		}
		_, chars, err := s.RedeemTicket(ctx, hash("tiket-"+player), "sg")
		if err != nil {
			t.Fatal(err)
		}
		return chars
	}
	if chars := issue(p2); len(chars) != 1 || chars[0].Name != "Bima" { // akun yang ditinggalkan tetap utuh
		t.Fatalf("karakter p2: %+v", chars)
	}

	// ---- iPhone ke Android. Mulai sebagai tamu, tautkan U5, lalu pindah ke Android ber-Google G5.
	p5, i5 := login(guest("T5"))
	hero(p5, "Citra")
	link(i5, unity("U5"), "", nil)
	p6, a6 := login(google("G5"))
	link(a6, unity("U5"), p5, nil)
	whose(a6, p5)
	if again, _ := login(google("G5")); again != p5 { // game dipasang ulang di Android itu
		t.Fatalf("G5 membuka %s, harusnya %s", again, p5)
	}
	// Kembali ke akun Google semula: tidak pernah hilang.
	if got := link(a6, google("G5"), "", ErrLinkedToOther); got.Other.PlayerID != p6 || got.Current.PlayerID != p5 {
		t.Fatalf("kembali: %+v", got)
	}
	link(a6, google("G5"), p6, nil)
	whose(a6, p6)
	whose(i5, p5)
	if again, _ := login(google("G5")); again != p6 {
		t.Fatalf("G5 membuka %s, harusnya kembali ke %s", again, p6)
	}

	// ---- Tamu yang kemudian berhasil login Google menjadi akun tetap.
	p7, t7 := login(guest("T7"))
	if got := link(t7, google("G7"), "", nil); got.PlayerID != p7 {
		t.Fatalf("naik dari tamu: %+v", got)
	}
	whose(t7, p7)
	if again, _ := login(google("G7")); again != p7 {
		t.Fatalf("G7 membuka %s", again)
	}
	if _, _, err := s.Login(ctx, guest("T7"), NewSession{Hash: hash("T7-lagi"), TTL: ttl, Platform: "android"}, false); !errors.Is(err, ErrUnknownIdentity) {
		t.Fatalf("kunci tamu lama masih berlaku: %v", err)
	}
	// Tamu yang akun Google-nya ternyata sudah punya pemain.
	p8, t8 := login(guest("T8"))
	if got := link(t8, google("G7"), "", ErrLinkedToOther); got.Other.PlayerID != p7 || got.Current.PlayerID != p8 {
		t.Fatalf("tamu dengan Google lama: %+v", got)
	}
	link(t8, google("G7"), p7, nil)
	whose(t8, p7)

	// ---- Blokir.
	s.ban(p7, true)
	if _, err := s.Session(ctx, hash(t8), ttl); !errors.Is(err, ErrBanned) {
		t.Fatalf("sesi saat diblokir: %v", err)
	}
	link(t8, unity("U7"), "", ErrBanned)
	blocked, row := newSession()
	if _, _, err := s.Login(ctx, google("G7"), row, true); !errors.Is(err, ErrBanned) {
		t.Fatalf("login saat diblokir: %v", err)
	}
	s.ban(p7, false)
	for _, session := range []string{blocked, t8, t7} { // blokir mengeluarkan semua perangkat
		if _, err := s.Session(ctx, hash(session), ttl); !errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("sesi %s setelah blokir: %v", session, err)
		}
	}
	_, t9 := login(guest("T9"))
	s.ban(p5, true)
	link(t9, unity("U5"), p5, ErrOtherAccountBanned)
	s.ban(p5, false)

	// ---- Paling banyak lima perangkat; yang paling lama tidak dipakai keluar.
	var devices []string
	var many string
	for range maxSessions + 2 {
		player, session := login(google("G10"))
		many, devices = player, append(devices, session)
		time.Sleep(3 * time.Millisecond)
		if len(devices) > 1 {
			whose(devices[0], player) // perangkat pertama terus dipakai
			time.Sleep(3 * time.Millisecond)
		}
	}
	whose(devices[0], many)
	for i, session := range devices[1:] {
		_, err := s.Session(ctx, hash(session), ttl)
		if gone := i < 2; gone != errors.Is(err, ErrSessionInvalid) {
			t.Fatalf("perangkat %d: %v", i+1, err)
		}
	}

	raceAccounts(t, s)
}

func raceAccounts(t *testing.T, s backend) {
	ctx := context.Background()
	const ttl = time.Hour
	run := func(n int, f func(i int)) {
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() { defer wg.Done(); f(i) }()
		}
		wg.Wait()
	}

	// Akun Google yang sama login pertama kali dari 16 permintaan bersamaan: satu pemain saja.
	for round := range 10 {
		who := google(fmt.Sprintf("GR%d", round))
		players := make([]string, 16)
		fresh := make([]bool, 16)
		run(16, func(i int) {
			var err error
			players[i], fresh[i], err = s.Login(ctx, who, NewSession{Hash: hash(fmt.Sprint(who, i)), TTL: ttl, Platform: "android"}, true)
			if err != nil {
				t.Error(err)
			}
		})
		made := 0
		for i := range players {
			if players[i] != players[0] {
				t.Fatalf("satu akun Google menjadi pemain %s dan %s", players[0], players[i])
			}
			if fresh[i] {
				made++
			}
		}
		if made != 1 {
			t.Fatalf("%d permintaan mengaku membuat pemain", made)
		}
	}

	// Delapan pemain menautkan Akun Unity yang sama bersamaan: tepat satu pemiliknya, sisanya diberi tahu.
	for round := range 10 {
		players := make([]string, 8)
		session := func(i int) string { return fmt.Sprintf("rebut-%d-%d", round, i) }
		for i := range players {
			players[i], _, _ = s.Login(ctx, google(session(i)), NewSession{Hash: hash(session(i)), TTL: ttl, Platform: "android"}, true)
		}
		who := unity(fmt.Sprintf("UR%d", round))
		results := make([]LinkResult, 8)
		linked := make([]bool, 8)
		run(8, func(i int) {
			var err error
			if results[i], err = s.Link(ctx, hash(session(i)), who, ""); err == nil {
				linked[i] = true
			} else if !errors.Is(err, ErrLinkedToOther) {
				t.Error(err)
			}
		})
		owner := slices.Index(linked, true)
		if owner < 0 || slices.Index(linked[owner+1:], true) >= 0 {
			t.Fatalf("pemilik Akun Unity: %v", linked)
		}
		// Semuanya setuju pindah bersamaan, sambil login ulang di perangkat yang sama.
		run(16, func(i int) {
			var err error
			if i < 8 {
				_, err = s.Link(ctx, hash(session(i)), who, players[owner])
			} else {
				_, _, err = s.Login(ctx, google(session(i-8)), NewSession{Hash: hash(session(i)), TTL: ttl, Platform: "android"}, true)
			}
			if err != nil && !errors.Is(err, ErrSessionInvalid) { // sesi keenam dan seterusnya memang dikeluarkan
				t.Error(err)
			}
		})
	}

	// Satu pemain menautkan dua Akun Unity berbeda dari dua perangkat bersamaan: hanya satu yang jadi.
	for round := range 10 {
		who := google(fmt.Sprintf("GU%d", round))
		session := func(i int) string { return fmt.Sprintf("dua-%d-%d", round, i) }
		for i := range 2 {
			if _, _, err := s.Login(ctx, who, NewSession{Hash: hash(session(i)), TTL: ttl, Platform: "android"}, true); err != nil {
				t.Fatal(err)
			}
		}
		errs := make([]error, 2)
		run(2, func(i int) { _, errs[i] = s.Link(ctx, hash(session(i)), unity(session(i)), "") })
		if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), ErrAlreadyLinked) {
			t.Fatalf("dua Akun Unity: %v", errs)
		}
	}

	// Dua perangkat bertukar akun bersamaan, berkali-kali: tidak boleh macet.
	a, _, _ := s.Login(ctx, google("tukar-a"), NewSession{Hash: hash("tukar-a"), TTL: ttl, Platform: "android"}, true)
	b, _, _ := s.Login(ctx, google("tukar-b"), NewSession{Hash: hash("tukar-b"), TTL: ttl, Platform: "android"}, true)
	for _, own := range []string{"a", "b"} {
		if _, err := s.Link(ctx, hash("tukar-"+own), unity("tukar-"+own), ""); err != nil {
			t.Fatal(err)
		}
	}
	run(8, func(i int) {
		device, target, who := "tukar-a", b, unity("tukar-b")
		if i%2 == 1 {
			device, target, who = "tukar-b", a, unity("tukar-a")
		}
		for turn := range 15 {
			if turn%2 == 1 {
				if target, who = a, unity("tukar-a"); i%2 == 1 {
					target, who = b, unity("tukar-b")
				}
			}
			if _, err := s.Link(ctx, hash(device), who, target); err != nil {
				t.Errorf("bertukar: %v", err)
			}
		}
	})

	// Hal yang sama dengan akun Google, yang sekaligus menjadi akun perangkatnya. Urutan penguncian diuji di sini.
	run(8, func(i int) {
		for turn := range 15 {
			device, target, who := "tukar-a", b, google("tukar-b")
			if (i+turn)%2 == 1 {
				target, who = a, google("tukar-a")
			}
			if i >= 4 {
				device = "tukar-b"
			}
			if _, err := s.Link(ctx, hash(device), who, target); err != nil {
				t.Errorf("bertukar Google: %v", err)
			}
		}
	})
}
