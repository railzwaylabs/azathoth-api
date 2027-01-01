# Azathoth API di VPS Linux

Paket ini menjalankan API Go dan PostgreSQL 18 melalui Docker Compose. Game server FishNet tetap menggunakan build dan proses Linux yang sudah Anda miliki. API tidak menjalankan CoreEngine. Server game perlu memanggil endpoint progres agar dunia online memakai penyimpanan baru.

## Sebelum deploy

Gunakan VPS dengan Docker Engine dan Docker Compose v2 atau lebih baru. Pengaturan produksi berada di `compose.vps.yaml`. File `docker-compose.yml` tetap untuk pengembangan lokal.

Compose membuat volume PostgreSQL 18 baru bernama `azathoth-backend_pgdata`. Jika sudah ada database pemain, cadangkan dan uji pemulihannya lebih dahulu. Jangan gunakan volume data PostgreSQL dari versi mayor lain secara langsung. Untuk memakai database eksternal, sesuaikan `AZ_DATABASE_URL` dan hapus ketergantungan pada layanan `db` di Compose. Migrasi SQL yang belum tercatat dijalankan otomatis saat API terhubung. Jangan menjalankan tes store terhadap database produksi.

## Konfigurasi

Dari direktori yang memuat `compose.vps.yaml`, jalankan langkah berikut satu kali.

```sh
umask 077
test -f .env.vps || cp vps.env.example .env.vps
chmod 600 .env.vps
mkdir -p .secrets
openssl rand -hex 32
openssl rand -hex 32
```

Edit `.env.vps`. Gunakan hasil pertama untuk `POSTGRES_PASSWORD` dan hasil kedua untuk `AZ_SERVER_KEY`. Jika FishNet sudah memiliki kunci, pertahankan kunci yang sama di kedua sisi. Gunakan kata sandi heksadesimal karena Compose menyisipkannya langsung ke URL PostgreSQL. Mengganti nilai di file setelah inisialisasi database tidak mengganti kata sandi di database.

Isi `AZ_UNITY_PROJECT_ID` dan `AZ_UNITY_ENVIRONMENT_ID` dari lingkungan yang sesuai. Untuk penautan Akun Unity isi `AZ_UNITY_ACCOUNTS_CLIENT_ID`. Untuk login Google Play Games, simpan berkas kredensial di `.secrets/google-play.json`, aktifkan `AZ_GOOGLE_CLIENT_FILE=/run/azathoth/google-play.json`, dan pastikan UID 65532 dapat membaca file. Batasi akses ke direktori ini. Jangan masukkan kredensial ke Git atau image.

## Menjalankan

```sh
dc() { docker compose --env-file .env.vps -f compose.vps.yaml "$@"; }
dc config --quiet
dc up -d --build --wait --wait-timeout 180
dc ps
curl -fsS http://127.0.0.1:8080/healthz
```

Health check yang berhasil mengembalikan `{"status":"ok"}`. Jika port host diubah, sesuaikan URL. Untuk melihat log gunakan `dc logs --tail=100 api`. Perintah `dc down` menghentikan layanan dengan mempertahankan volume database. Hindari opsi penghapusan volume.

Jika menerima image prabangun `azathoth-api-linux-amd64.tar.gz`, jalankan `docker load -i azathoth-api-linux-amd64.tar.gz`, isi `AZ_API_IMAGE=azathoth-api:authority-check`, lalu gunakan `dc up -d --no-build --wait --wait-timeout 180`. Image ini khusus x86-64. VPS ARM64 dapat membangun dari source.

## Menghubungkan server Linux yang sudah ada

API hanya dipublikasikan di loopback VPS. PostgreSQL hanya ada di jaringan internal Compose. Untuk client publik, arahkan reverse proxy HTTPS ke `127.0.0.1:8080`. Jangan publikasikan endpoint khusus game server melalui proxy publik. Bila FishNet dijalankan sebagai proses pada VPS yang sama dan mengizinkan HTTP loopback, gunakan pengaturan berikut. Jika build mengharuskan HTTPS gunakan URL HTTPS internal yang sesuai.

| Environment FishNet | Nilai |
| --- | --- |
| `AZATHOTH_API_URL` | `http://127.0.0.1:8080` atau URL internal |
| `AZATHOTH_SERVER_KEY` | Nilai yang sama dengan `AZ_SERVER_KEY` |
| `AZATHOTH_REGION` | ID region pemain, misalnya `sg` |
| `AZATHOTH_SERVER_PORT` | Port UDP server yang ada, misalnya `7770` |

Jika FishNet ada di container lain, gunakan jaringan Docker bersama dan URL `http://api:8080`. Loopback di dalam container menunjuk ke container itu sendiri. Compose ini tidak mengubah konfigurasi atau menjalankan ulang FishNet.

## Kontrak penyimpanan dunia

Kedua endpoint berikut menerima POST JSON dengan header `X-Server-Key` dari game server. Jangan pernah menyertakan kunci di aplikasi pemain.

- `/v1/world/open` memerlukan `player_id`, `character_id`, dan `region`. Server memperoleh `revision`, `save`, `level`, dan `map_id`. Save kosong menandakan progres server belum ada. Setiap open mengganti revisi agar sesi lama kehilangan akses tulis.
- `/v1/world/save` memerlukan identitas yang sama, revisi terakhir, level, map ID dan `save` berupa string berisi objek JSON maksimal 1 MiB. Gunakan revisi baru dari respons. Jika mendapat HTTP 409 hentikan penulisan dari sesi lama. Jangan mengirim ulang keadaan lama dengan nomor revisi yang baru.
- Pada kehilangan respons setelah penulisan, buka kembali progres dan gunakan hasil yang tersimpan. Simpan hanya hasil yang sudah dihitung dan divalidasi game server. Endpoint ini tidak memvalidasi sendiri rumus damage atau drop.
- Build FishNet lama yang belum mengirim permintaan tersebut tetap memakai alur sebelumnya. Tidak ada impor otomatis save lokal pemain.

## Cadangan

```sh
umask 077
dc exec -T db pg_dump -U azathoth -d azathoth -Fc > "azathoth-$(date +%Y%m%d-%H%M%S).dump"
```

Simpan salinan di lokasi terpisah. Uji pemulihan pada database kosong sebelum upgrade. Untuk rollback image, gunakan tag versi yang sudah Anda simpan dan jalankan kembali dengan `--no-build`. Migrasi 004 menambah dua kolom tanpa menghapus kolom lama.
