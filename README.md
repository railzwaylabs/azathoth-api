# azathoth-api

Pintu login Azathoth Online. Memeriksa akun platform pemain, memberi `session_id`, lalu menukarnya dengan tiket sekali pakai
untuk masuk ke game server FishNet. `session_id` hanya lewat HTTPS; koneksi FishNet tidak terenkripsi, jadi hanya tiket yang dikirim ke sana.

```
HP pemain    GET  /ping                 (tanpa isi, untuk mengukur jarak ke server)
             <- 204
             POST /v1/login             {"provider":"google_play_games","token":"<kode>","platform":"android","app_version":"0.1.0"}
             <- {"session_id":"azs_...","expires_in":2592000,"new":false,"player_id":"849201753","regions":[...],"links":[...]}

HP pemain, semuanya dengan Authorization: Bearer <session_id>
             GET  /v1/account           memeriksa sesi saat game dibuka
             <- {"player_id":"...","regions":[{"id":"sg","characters":2}],"links":[{"provider":"unity"}]}
                regions kosong = belum punya karakter; urutannya dari yang terakhir dimainkan
             POST /v1/tickets           <- {"ticket":"...","expires_in":60}
             POST /v1/links             {"provider":"unity","token":"<ID token Akun Unity>"}
             <- {"status":"linked","player_id":"...","regions":[...],"links":[...]}

Game server, semuanya dengan X-Server-Key: <AZ_SERVER_KEY>
             POST /v1/tickets/redeem    {"ticket":"...","region":"sg"}
             <- {"player_id":"...","characters":[...]}      hanya karakter di region itu
             POST /v1/characters        {"player_id":"...","region":"sg","name":"...","class_id":"...","map_id":"...","slots":3}
             <- karakter baru           slots = batas jumlah karakter per region, ditentukan game server
             POST /v1/characters/enter  {"player_id":"...","region":"sg","character_id":"..."}
             POST /v1/characters/delete {"player_id":"...","region":"sg","character_id":"..."}

Pemantauan   GET  /healthz
```

Gagal selalu `{"error":"<kode>"}`: `bad_request` 400, `invalid_token` 401, `invalid_session` 401, `bad_server_key` 401,
`account_banned` 403, `other_account_banned` 403, `ticket_invalid` 404, `character_not_found` 404, `name_taken` 409,
`slots_full` 409, `linked_to_other` 409, `already_linked` 409, `unavailable` 503, `provider_unavailable` 503 (belum diatur di `.env`).

## Akun

PlayerId dibuat API ini (sembilan angka) dan menjadi pemilik karakter. Akun di luar game hanya pintu ke PlayerId itu:

| provider | token yang dikirim HP | dipakai untuk |
|---|---|---|
| `google_play_games` | kode dari `requestServerSideAccess`, sekali pakai | login otomatis di Android |
| `apple_game_center` | belum ada, dijawab `provider_unavailable` | login otomatis di iPhone |
| `guest` | kosong = tamu baru, `guest_key` ikut di jawaban; sesudahnya kirim `guest_key` itu | cadangan: Editor, APK tes, login platform gagal |
| `unity` | ID token Akun Unity, paling lama 15 menit | hanya `/v1/links`: akun yang sama di Android dan iPhone |

Pindah perangkat lewat Akun Unity:

1. Di perangkat lama, Pengaturan > Hubungkan Akun Unity. Pemain membuat atau membuka Akun Unity di browser; permintaan ke API sama.
2. Di perangkat baru, menautkan Akun Unity yang sama dijawab 409 `linked_to_other` beserta `current` dan `other`
   (ID dan nama karakter). Belum ada yang berubah; game menampilkannya dan bertanya.
3. Kalau pemain setuju, kirim ulang dengan `"switch_to":"<player_id milik other>"`. Jawabannya `"status":"switched"`.
   `session_id` tidak berganti, tetapi sekarang milik pemain itu, jadi game harus keluar dari dunia dan memuat ulang akunnya.

Setelah pindah, akun platform di perangkat itu ikut membuka pemain yang sama, juga setelah game dipasang ulang. Pemain yang
ditinggalkan tidak dihapus: tautkan `google_play_games` dari perangkat itu untuk kembali. Kode Google hanya bisa dipakai sekali,
jadi minta kode baru untuk permintaan `switch_to`.

Tamu tidak punya jalan kembali ke karakter yang ditinggalkan (hanya admin), jadi game harus memperingatkannya sebelum pindah.

Versi game yang lama masih dilayani: `/v1/login` dan `/v1/account` dengan `Authorization: Bearer <access token Unity>`.
Hapus `legacyPlayer` di `internal/httpapi` setelah game diperbarui.

Satu API melayani semua region: akun dan nama karakter berlaku di seluruh game, karakternya terikat ke satu region.

## Menjalankan

```
go run .
```

Setelan dibaca dari `.env` (contoh: `.env.example`). Untuk memakai PostgreSQL: `docker compose up -d`,
lalu isi `AZ_DATABASE_URL`. Migrasi di `internal/store/migrations` jalan sendiri saat API menyala.

## Tes

```
go test ./...
```

Isi `AZ_TEST_DATABASE_URL` dan `AZ_TEST_HTTP_DATABASE_URL` (dua database berbeda) untuk ikut menguji PostgreSQL. Yang pertama
dikosongkan, jadi pakai yang khusus tes.

## Sebelum rilis

- Pasang di belakang HTTPS (Traefik atau Caddy). `session_id` dan token akun tidak boleh lewat HTTP biasa.
- Jangan teruskan `/v1/tickets/redeem` dan `/v1/characters` ke internet; cukup jaringan internal tempat game server berada.
- Batasi `/v1/login` dan `/v1/links` per IP di reverse proxy. Login tamu membuat pemain baru tanpa bukti apa pun.
- Pakai database dan `AZ_SERVER_KEY` yang berbeda untuk production, dan `AZ_ALLOW_MEMORY_STORE=false`.

Mengembalikan karakter yang terhapus (gagal kalau namanya sudah dipakai orang lain; ganti dulu `name`-nya):
`UPDATE characters SET deleted_at = NULL WHERE id = '...';`

Melihat akun seorang pemain: `SELECT provider, display_name, linked_at, last_used_at FROM player_identities WHERE player_id = '...';`

Mengeluarkan semua perangkat: `DELETE FROM sessions WHERE player_id = '...';`

Memblokir akun: `UPDATE players SET banned_until = 'infinity', ban_reason = '...' WHERE id = '...';`

## Checkpoint dunia untuk FishNet

Semua endpoint berikut memakai `POST` dan `X-Server-Key`. Satu koneksi karakter hanya boleh punya satu penulis. Server lama tetap bisa memakai `/v1/world/open` dan `/v1/world/save` dengan format lama. Endpoint tambahan ini tidak mengubah frekuensi penyimpanan server lama.

1. Panggil `/v1/world/open` dengan `player_id`, `character_id` dan `region`. Muat `save` terakhir beserta `map_id` dan `level`. Simpan `revision` dari API untuk penulisan berikutnya. Setiap open menaikkan versi penyimpanan, membatalkan penulis lama dan memulai urutan aksi baru dari nol.
2. Hitung aksi di memori server. Naikkan `gameplay_revision` untuk setiap perubahan yang diterima. Kirim satu snapshot lengkap untuk beberapa langkah lewat `/v1/world/checkpoint`. Nomor aksi boleh melompat. Semua kolom identitas dan snapshot wajib diisi. `save` adalah string berisi objek JSON hingga 1 MiB, seperti pada `/save`.
3. Setelah respons sukses, gunakan `revision` yang dikembalikan untuk checkpoint berikutnya. `gameplay_revision` dalam respons menunjukkan aksi terakhir yang tercakup pada snapshot itu.

Contoh setelah 40 langkah, dengan `revision` awal 7. Isi `save` disederhanakan untuk menunjukkan format transport.

```json
{
  "player_id": "p1",
  "character_id": "04956e50-289e-438d-9ec7-5747b103ff21",
  "region": "sg",
  "revision": 7,
  "gameplay_revision": 40,
  "save": "{\"x\":40}",
  "level": 1,
  "map_id": "MAP_001"
}
```

Respons HTTP 200 adalah `{"revision":8,"gameplay_revision":40}`. Jika respons hilang, ulangi permintaan identik dengan `revision` 7 dan isi `save` persis sama. Selama checkpoint itu masih yang terbaru dan belum ada open baru, API mengembalikan versi 8 tanpa menulis dua kali.

### Integrasi dan pemulihan

- Urutkan penulisan per karakter. Selama satu permintaan berjalan, gabungkan perubahan posisi berikutnya di memori. Setelah sukses, kirim snapshot terbaru yang belum tersimpan. Jangan menurunkan urutan aksi jika respons datang terlambat.
- Gunakan checkpoint berkala untuk posisi biasa. Simpan segera untuk transisi map, encounter, perubahan ekonomi atau progres penting, dan sebelum melepas sesi. Tunggu konfirmasi penyimpanan sebelum menyatakan perubahan penting selesai. Saat proses mati, perubahan sejak checkpoint sukses terakhir dapat hilang.
- Setelah checkpoint pertama, gunakan endpoint checkpoint hingga sesi berakhir, termasuk untuk simpan langsung. `/v1/world/save` ditolak pada sesi itu karena tidak membawa nomor aksi. Server lama dapat membuka sesi baru seperti biasa.
- HTTP 409 `world_conflict` berarti versi usang, isi retry berbeda, urutan aksi mundur, atau kepemilikan tidak berlaku. Hentikan penulis tersebut. Jangan menaikkan versi sendiri atau membuka ulang sesi untuk menimpa progres. Muat ulang progres saat karakter masuk kembali dengan sesi yang sah. Saat terjadi timeout atau HTTP 503, ulangi snapshot yang sama dengan jeda dan batas percobaan.
- Migrasi `005_world_checkpoint.sql` dijalankan saat startup. Perbarui semua instance API sebelum mengaktifkan checkpoint di FishNet. PostgreSQL menyimpan snapshot terakhir. Mode memori tetap kehilangan data saat restart.
