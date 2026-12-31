# GoDriving — Darmowy Auto-Rezerwator Terminów WORD (Zero-Trust)

**GoDriving** to otwartoźródłowa aplikacja webowa (**Go + HTMX + PostgreSQL + Redis**) połączona z lekką wtyczką przeglądarkową (**Chrome / Edge / Brave / Firefox MV3**), która pozwala tysiącom osób jednocześnie i całkowicie **za darmo** polować na wcześniejsze terminy egzaminu na prawo jazdy w `info-kierowca.pl` — **bez oddawania hasła do Profilu Zaufanego, numeru PKK ani ciasteczek sesyjnych na żaden serwer**.

> Projekt czerpie z wiedzy o API i mechanice portalu `info-kierowca.pl` udokumentowanej w [FilipNowakowicz/info-kierowca-notifier](https://github.com/FilipNowakowicz/info-kierowca-notifier), przenosząc ideę z narzędzia dla jednej osoby na architekturę wielodostępową dla tysięcy użytkowników.

---

## Mocna strona GoDriving — dlaczego to działa lepiej niż płatne boty?

Płatne boty do rezerwacji egzaminów mają dwa fundamentalne problemy: **kosztują abonament** i często wymagają **przekazania sesji lub dostępu do konta powiązanego z Profilem Zaufanym** (który daje dostęp do ePUAP, ZUS, podatków i recept). Z kolei narzędzia jednoosobowe skanują tylko raz na ~7 minut, bo portal nakłada twardy limit ~10 wyszukiwań/godzinę.

**GoDriving rozwiązuje oba problemy naraz dzięki architekturze Zero-Trust + Crowdsourced Scanning:**

| Cecha | Płatne boty centralne | Narzędzie 1-osobowe (lokalne) | **GoDriving (Zero-Trust)** |
|---|---|---|---|
| Koszt dla użytkownika | Abonament | Darmowe | **100% darmowe (Open Source)** |
| Bezpieczeństwo Profilu Zaufanego i ciasteczek | Ryzyko (dane/sesja na cudzym serwerze) | Zostają lokalnie | **Zostają wyłącznie w Twojej przeglądarce** |
| Częstotliwość skanowania Polski | Wysoka (wymaga farm proxy) | 1 raz na ~7 min | **Co kilkanaście sekund (rośnie z liczbą użytkowników)** |
| Kolizje o 1 wolne miejsce | Częsty wyścig wielu kont | Brak (1 osoba) | **Kolejka anty-kolizyjna FIFO (Redis `SETNX`)** |
| Koszt utrzymania serwera dla tysięcy osób | Wysoki (headless Chrome + proxy) | — | **Bliski 0 zł (1 lekka binarka Go)** |

### 4 filary tej architektury

1. **Deduplikacja 5-w-1 (91 ośrodków = tylko 19 zapytań):**
   Endpoint `POST /bknd/exam/api/v1/Schedules/user/MultipleCentersExams` przyjmuje dokładnie **5 ośrodków WORD** w jednym zapytaniu. W całej Polsce jest ich 91 — czyli **19 zapytań pokrywa cały kraj**. Koordynator w Go (`internal/engine/coordinator.go`) łączy aktywne reguły tysięcy użytkowników w minimalną listę unikalnych par `(word_id, category)` i pakuje je w paczki po 5 ośrodków.
2. **Crowdsourced Scanning (im więcej użytkowników, tym szybciej dla każdego):**
   Każda zalogowana wtyczka (za zgodą użytkownika) dokłada maksymalnie **8 zapytań na godzinę** (bezpiecznie poniżej limitu 10/h na `info-kierowca.pl`) i odsyła na serwer **wyłącznie publiczną listę wolnych terminów** (bez PKK, PESEL, nazwiska i ciasteczek).
   - **1 użytkownik:** skanuje co ~7 min (jak narzędzie lokalne).
   - **50 użytkowników:** 400 zapytań/h → cała Polska odświeżana co **~3 minuty**.
   - **500 użytkowników:** 4000 zapytań/h → cała Polska odświeżana co **~15 sekund**, z rozproszonych domowych IP i bez banów serwerowni.
3. **Kolejka anty-kolizyjna FIFO (`Redis SETNX` + natychmiastowy fallback):**
   Gdy zwolni się 1 termin, a poluje na niego 50 osób, `internal/engine/dispatcher.go` zakłada atomową blokadę w Redisie i wysyła komendę `book_slot` wyłącznie **pierwszej osobie z kolejki FIFO**. Jeśli jej sesja zdążyła wygasnąć (`auth_expired`), blokada jest zwalniana w milisekundach, a termin natychmiast trafia do kolejnej osoby.
4. **Zero-Trust, Fail-Closed i Double Opt-In po stronie wtyczki:**
   - Wtyczka sama odświeża lokalnie JWT (`GET /bknd/auth/api/v1/jwt/refresh` co 8 min).
   - Przed kliknięciem ostatecznego `Potwierdź i przejdź dalej` weryfikuje w modalu podsumowania dokładną datę, godzinę, typ egzaminu i nazwę ośrodka WORD — przy jakiejkolwiek niejednoznaczności zatrzymuje się zamiast klikać w ciemno.
   - Auto-potwierdzanie wymaga **podwójnej zgody**: trybu `auto_confirm` w regule na stronie **oraz** włączonego przełącznika w popupie wtyczki.
   - Po utworzeniu rezerwacji weryfikuje jej status przez ~45 s (`GET /bknd/exam/api/v1/Reservations/{id}`), aby wykryć ewentualne asynchroniczne anulowanie przez portal, i kieruje użytkownika na `info-kierowca.pl/cases` (ok. 30 min na opłacenie egzaminu).

---

## Jak to działa (architektura)

```mermaid
flowchart LR
    subgraph Browser["Przeglądarka użytkownika (Zero-Trust)"]
        Portal["info-kierowca.pl\n(Profil Zaufany / mObywatel\nciasteczka + PKK zostają tu)"]
        Ext["Wtyczka GoDriving MV3\n(JWT refresh, max 8 req/h,\nlokalna auto-rezerwacja)"]
        Ext <-->|"credentials: include\n(nigdy nie wychodzą poza PC)"| Portal
    end

    subgraph Backend["Centralny Backend Go (1 binarka)"]
        Hub["WebSocket + SSE Hub"]
        Coord["Scan Coordinator\n(paczki po 5 WORD)"]
        Disp["Fair FIFO Dispatcher\n(anty-kolizyjny)"]
        Web["Panel WWW\n(Go + HTMX + Tailwind)"]
        Notif["Powiadomienia\n(ntfy.sh / Telegram)"]
    end

    subgraph Data["Warstwa danych"]
        PG[("PostgreSQL\nkonta, reguły, historia")]
        Redis[("Redis\ncache slotów, SETNX lock,\nPub/Sub")]
    end

    Ext <-->|"WebSocket: tylko publiczne sloty\ni komendy scan_job / book_slot"| Hub
    Hub <--> Coord
    Hub <--> Disp
    Coord <--> PG
    Coord <--> Redis
    Disp <--> PG
    Disp <--> Redis
    Disp --> Notif
    Web <--> PG
    Web <--> Redis
    Web <--> Hub
```

---

## Szybki start

### 1. Uruchomienie przez Docker Compose (zalecane)

```bash
docker compose up --build
```

Aplikacja uruchomi się pod adresem **http://localhost:8080** (PostgreSQL automatycznie uruchomi migracje ze schematu `internal/store/migrations.sql`).

### 2. Uruchomienie lokalne (tryb deweloperski)

```bash
# Uruchom PostgreSQL i Redis
make deps

# Uruchom backend Go
make dev
```

### 3. Instalacja wtyczki przeglądarkowej (`extension/`)

**Chrome / Edge / Brave:**
1. Otwórz `chrome://extensions` i włącz **Tryb dewelopera** (*Developer mode*).
2. Kliknij **Załaduj rozpakowane** (*Load unpacked*) i wskaż katalog `extension/`.
3. Zarejestruj darmowe konto na `http://localhost:8080`, wygeneruj **Token parowania** (`gdext_...`) i wklej go w popupie wtyczki.
4. Zaloguj się normalnie na `https://info-kierowca.pl` (mObywatel lub Profil Zaufany). Wtyczka wykryje aktywną sesję i kategorię PKK oraz połączy się z serwerem przez WebSocket.

**Firefox:**
1. Otwórz `about:debugging#/runtime/this-firefox`.
2. Kliknij **Load Temporary Add-on…** i wskaż plik `extension/manifest.json`.

---

## Wdrożenie produkcyjne (VPS + Caddy + HTTPS/WSS)

1. Ustaw rekord DNS `A` domeny (np. `godriving.pl`) na IP swojego VPS-a.
2. Skopiuj szablon zmiennych i uzupełnij domenę oraz sekrety:
   ```bash
   cp .env.prod.example .env.prod
   # wygeneruj sekrety np. przez: openssl rand -hex 32
   ```
3. Uruchom stos produkcyjny (`Caddy` z automatycznym Let's Encrypt, zamknięte porty Postgresa/Redisa, `ulimit 65535` pod WebSockety):
   ```bash
   make prod-up
   ```
   Aplikacja będzie dostępna pod `https://twojadomena.pl`, a polityka prywatności (wymagana przez sklepy wtyczek) pod `https://twojadomena.pl/privacy`.

### Pakowanie wtyczki pod Chrome Web Store i Firefox AMO

Skrypt `scripts/package-extension.sh` automatycznie buduje dwie gotowe paczki `.zip` w katalogu `dist/`, zawężając `host_permissions` wyłącznie do `https://info-kierowca.pl/*` oraz Twojej domeny i ustawiając docelowy adres serwera:

```bash
make package-ext PUBLIC_URL=https://twojadomena.pl
```

Wynikowe archiwa:
- `dist/godriving-extension-chrome-v0.1.0.zip` → do wysłania w **Chrome Web Store** (działa też na Edge, Brave, Opera, Vivaldi).
- `dist/godriving-extension-firefox-v0.1.0.zip` → do wysłania w **Firefox Add-ons (AMO)**.

---

## Konfiguracja (zmienne środowiskowe)

Przykładowy plik znajduje się w `.env.example`:

| Zmienna | Domyślna wartość | Opis |
|---|---|---|
| `ADDR` | `:8080` | Adres nasłuchu serwera HTTP/WS |
| `PUBLIC_URL` | `http://localhost:8080` | Publiczny URL pokazywany w panelu do konfiguracji wtyczki |
| `DATABASE_URL` | `postgres://godriving:godriving@localhost:5432/godriving?sslmode=disable` | Połączenie do PostgreSQL |
| `REDIS_URL` | `redis://localhost:6379/0` | Połączenie do Redisa |
| `SESSION_SECRET` | losowy przy starcie | Sekret sesji (ustaw stałą wartość na produkcji) |
| `SECURE_COOKIES` | `false` | Ustaw `true` za reverse proxy z HTTPS (np. Caddy/Nginx) |
| `SCAN_TICK_INTERVAL` | `5s` | Jak często koordynator przydziela nowe paczki skanowania |
| `SLOT_STALE_AFTER` | `90s` | Po jakim czasie cache danego WORD-a wymaga odświeżenia |
| `NODE_MIN_INTERVAL` | `6m` | Minimalny odstęp między zadaniami dla tej samej wtyczki |
| `CLAIM_TTL` | `90s` | Czas wyłącznej blokady slotu w kolejce FIFO |
| `NTFY_BASE_URL` | `https://ntfy.sh` | Serwer powiadomień push `ntfy` |
| `TELEGRAM_BOT_TOKEN` | *(puste)* | Opcjonalny token bota Telegram do powiadomień |

---

## Struktura projektu

```text
.
├── cmd/server/main.go         # Punkt startowy serwera HTTP/WS/SSE i koordynatora
├── internal/
│   ├── auth/                  # Hashowanie haseł (bcrypt) i tokenów (SHA-256)
│   ├── catalog/               # Wbudowany katalog 91 ośrodków WORD i 17 kategorii
│   ├── config/                # Konfiguracja ze zmiennych środowiskowych
│   ├── domain/                # Modele domenowe i protokół komunikatów WebSocket
│   ├── engine/                # Scan Coordinator (5-WORD), Matcher, Fair FIFO Dispatcher
│   ├── hub/                   # Współbieżny Hub WebSocket (wtyczki) i SSE (dashboard)
│   ├── notify/                # Powiadomienia push (ntfy.sh, Telegram)
│   ├── store/                 # Repozytorium PostgreSQL (pgxpool) + Redis (cache/SETNX/PubSub)
│   └── web/                   # Serwer HTTP Go 1.27.5 + szablony HTML (HTMX + Tailwind)
├── extension/                 # Wtyczka MV3 Zero-Trust (Chrome / Edge / Firefox)
├── docker-compose.yml         # PostgreSQL 16 + Redis 7 + aplikacja Go
├── Dockerfile                 # Multi-stage build jednej binarki (~15 MB)
├── CONTRIBUTING.md            # Instrukcja dla osób chcących rozwijać projekt
└── Makefile                   # Komendy pomocnicze (up, down, deps, dev, test, build)
```

---

## Testy

```bash
go test -v -race ./...
node --check extension/background.js extension/content.js extension/popup.js
```

## Chcesz pomóc rozwijać projekt?

Każda pomoc — w backendzie Go, wtyczce przeglądarkowej, UI/HTMX czy testowaniu selektorów DOM na żywym `info-kierowca.pl` — jest mile widziana! Zajrzyj do **[CONTRIBUTING.md](CONTRIBUTING.md)**, gdzie opisaliśmy zasady bezpieczeństwa Zero-Trust, konfigurację środowiska i listę zadań na start.

## Zastrzeżenie

GoDriving jest niezależnym, nieoficjalnym narzędziem edukacyjnym i open-source, niepowiązanym z PWPW ani `info-kierowca.pl`. Korzysta z nieudokumentowanego API portalu, które może w każdej chwili ulec zmianie — używaj go odpowiedzialnie i zgodnie z regulaminem serwisu.
