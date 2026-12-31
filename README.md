# azathoth-api

Pintu login Azathoth Online. Memeriksa token Unity, lalu memberi tiket sekali pakai untuk masuk ke game server FishNet.

```
HP pemain    GET  /ping                 (tanpa isi, untuk mengukur jarak ke server)
             <- 204
             GET  /v1/account           Authorization: Bearer <access token Unity>
             <- {"player_id":"...","regions":[{"id":"sg","characters":2}]}   yang terakhir dimainkan lebih dulu
             POST /v1/login             Authorization: Bearer <access token Unity>
             <- {"ticket":"...","expires_in":60}

Game server, semuanya dengan X-Server-Key: <AZ_SERVER_KEY>
             POST /v1/tickets/redeem    {"ticket":"...","region":"sg"}
             <- {"player_id":"...","characters":[...]}      hanya karakter di region itu
             POST /v1/characters        {"player_id":"...","region":"sg","name":"...","class_id":"...","map_id":"...","slots":3}
             <- karakter baru           slots = batas jumlah karakter per region, ditentukan game server
             POST /v1/characters/enter  {"player_id":"...","region":"sg","character_id":"..."}
             POST /v1/characters/delete {"player_id":"...","region":"sg","character_id":"..."}

Pemantauan   GET  /healthz
```

Gagal selalu `{"error":"<kode>"}`: `bad_request` 400, `invalid_token` 401, `bad_server_key` 401, `account_banned` 403,
`ticket_invalid` 404, `character_not_found` 404, `name_taken` 409, `slots_full` 409, `unavailable` 503.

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

Isi `AZ_TEST_DATABASE_URL` untuk ikut menguji PostgreSQL. Database itu dikosongkan, jadi pakai yang khusus tes.

## Sebelum rilis

- Pasang di belakang HTTPS (Traefik atau Caddy). Token Unity tidak boleh lewat HTTP biasa.
- Jangan teruskan `/v1/tickets/redeem` dan `/v1/characters` ke internet; cukup jaringan internal tempat game server berada.
- Batasi `/v1/login` per IP di reverse proxy.
- Pakai database dan `AZ_SERVER_KEY` yang berbeda untuk production, dan `AZ_ALLOW_MEMORY_STORE=false`.

Mengembalikan karakter yang terhapus (gagal kalau namanya sudah dipakai orang lain; ganti dulu `name`-nya):
`UPDATE characters SET deleted_at = NULL WHERE id = '...';`

Memblokir akun: `UPDATE players SET banned_until = 'infinity', ban_reason = '...' WHERE id = '...';`
