# GoDriving — Darmowy Auto-Rezerwator Terminów WORD (Zero-Trust)

Skalowalna aplikacja webowa w **Go + HTMX + PostgreSQL + Redis** wraz z lekką wtyczką przeglądarkową (**Chrome/Edge/Firefox MV3**), umożliwiająca tysiącom użytkowników bezpłatne monitorowanie i automatyczną rezerwację wcześniejszych terminów egzaminów na `info-kierowca.pl` — **bez oddawania haseł Profilu Zaufanego, numerów PKK ani ciasteczek sesyjnych na serwer**.

## Dlaczego ta architektura skaluje się na tysiące użytkowników za 0 zł?

1. **Deduplikacja skanowania (5 WORD-ów w 1 zapytaniu):**
   Endpoint `POST /bknd/exam/api/v1/Schedules/user/MultipleCentersExams` wymaga dokładnie 5 `organizationId`. W całej Polsce jest 91 ośrodków WORD/MORD/PORD/DORD — **19 zapytań pokrywa cały kraj**. Koordynator w Go (`internal/engine/coordinator.go`) grupuje aktywne reguły użytkowników po `(word_id, category)` i pakuje je w paczki po 5 ośrodków.
2. **Crowdsourced Scanning (rozproszone skanowanie z przeglądarek):**
   Każda podłączona wtyczka (po zgodzie użytkownika) wykonuje maksymalnie 8 zapytań/h (bezpiecznie poniżej limitu 10/h na `info-kierowca.pl`), odsyłając na serwer **wyłącznie publiczną listę wolnych slotów** (bez PKK, PESEL, nazwiska i ciasteczek). Przy 100 podłączonych użytkownikach cała Polska jest skanowana co kilka sekund z rozproszonych IP, bez farm proxy i banów.
3. **Kolejka anty-kolizyjna FIFO (Redis `SETNX`):**
   Gdy pojawi się 1 wolne miejsce, a poluje na nie 50 osób, `internal/engine/dispatcher.go` zakłada atomową blokadę w Redisie i wysyła komendę `book_slot` wyłącznie pierwszej osobie z kolejki FIFO. Jeśli jej sesja wygasła (`auth_expired`), blokada jest zwalniana w milisekundach i termin natychmiast przechodzi do kolejnej osoby.
4. **Zero-Trust + Fail-Closed po stronie wtyczki (`extension/`):**
   - Wtyczka utrzymuje lokalnie sesję (`GET /bknd/auth/api/v1/jwt/refresh` co 8 min).
   - Przed kliknięciem ostatecznego `Potwierdź i przejdź dalej` weryfikuje w oknie podsumowania dokładną datę, godzinę, typ egzaminu oraz nazwę ośrodka WORD (wzorowane na `info-kierowca-notifier`).
   - Wymaga podwójnej zgody (*double opt-in*): tryb `auto_confirm` w regule na stronie **oraz** zaznaczony przełącznik we wtyczce.
   - Po utworzeniu rezerwacji monitoruje `GET /bknd/exam/api/v1/Reservations/{id}` przez ~45 s, żeby wykryć ewentualne asynchroniczne anulowanie przez portal, i otwiera ekran płatności (`info-kierowca.pl/cases`).

## Szybki start (Docker Compose)

```bash
docker compose up --build
```

Aplikacja uruchomi się pod adresem **http://localhost:8080** (PostgreSQL automatycznie wykona migracje przy starcie).

## Uruchomienie lokalne (tryb deweloperski)

```bash
# 1. Uruchom bazę i Redisa
docker compose up -d postgres redis

# 2. Uruchom backend Go
go run ./cmd/server
```

## Instalacja wtyczki przeglądarkowej (Chrome / Edge / Brave)

1. Otwórz `chrome://extensions` i włącz **Tryb dewelopera** (Developer mode).
2. Kliknij **Załaduj rozpakowane** (*Load unpacked*) i wskaż katalog `extension/`.
3. Zarejestruj konto na `http://localhost:8080`, wygeneruj **Token parowania** (`gdext_...`) i wklej go w popupie wtyczki.
4. Zaloguj się normalnie na `https://info-kierowca.pl` (mObywatel lub Profil Zaufany) — wtyczka automatycznie wykryje aktywną sesję oraz kategorię PKK i połączy się z serwerem przez WebSocket.

## Testy

```bash
go test -v -race ./...
```

## Struktura projektu

- `cmd/server/main.go` — punkt startowy serwera HTTP/WS/SSE i koordynatora.
- `internal/catalog/` — wbudowany katalog 91 ośrodków WORD i 17 kategorii prawa jazdy.
- `internal/store/` — repozytorium PostgreSQL (`pgxpool` + migracje) oraz warstwa Redis (cache terminów, locki `SETNX`, Pub/Sub).
- `internal/engine/` — koordynator skanowania (`coordinator.go`), matcher reguł (`matcher.go`), kolejka anty-kolizyjna FIFO (`dispatcher.go`).
- `internal/hub/` — współbieżny Hub WebSocket dla tysięcy wtyczek oraz Hub SSE dla live dashboardu.
- `internal/web/` — serwer HTTP Go 1.24 + szablony HTML + HTMX + Tailwind CSS.
- `internal/notify/` — powiadomienia `ntfy.sh` i Telegram.
- `extension/` — wtyczka MV3 (Chrome/Firefox): `background.js`, `content.js`, `popup.html`.
