# Współpraca przy GoDriving (Contributing Guide)

Cieszymy się, że chcesz pomóc rozwijać **GoDriving**! Ten projekt powstaje po to, aby każdy zdający egzamin na prawo jazdy w Polsce miał dostęp do **darmowego, bezpiecznego i otwartego** narzędzia do wyszukiwania wcześniejszych terminów — bez abonamentów i bez oddawania obcym dostępu do Profilu Zaufanego.

Poniżej znajdziesz zasady bezpieczeństwa, instrukcję uruchomienia środowiska oraz listę obszarów, w których najłatwiej zacząć.

---

## 1. Złote zasady projektu (nie negocjujemy ich)

Każdy Pull Request musi zachowywać poniższe niezmienniki **Zero-Trust** i **Good Citizen**:

1. **Zero wrażliwych danych na serwerze:**
   - Wtyczka **nigdy** nie może wysyłać na backend ciasteczek `__Secure-PUDOJT` / `__Secure-PUDOJTMD`, haseł Profilu Zaufanego, kodów SMS, numeru PKK, PESEL-u, imienia ani nazwiska.
   - Serwer przetwarza wyłącznie publiczne dane o terminach (`organization_id`, `word_name`, `exam_type`, `datetime`, `places`, `exam_id`), reguły użytkowników oraz metadane połączenia.
2. **Szanujemy limity `info-kierowca.pl`:**
   - Nie obniżamy bezpiecznego limitu skanowania poniżej marginesu pod portalowym limitem 10 req/h (domyślnie max 8 req/h na wtyczkę, min. 6 minut odstępu) i zawsze respektujemy nagłówki `429`, `x-ratelimit-remaining`, `x-ratelimit-reset` oraz `Retry-After`.
3. **Rezerwacja musi być *Fail-Closed* i *Double Opt-In*:**
   - Jeśli selektor DOM w `extension/content.js` wykryje niejednoznaczność (np. dwa pasujące wiersze albo niezgodną nazwę ośrodka WORD w podsumowaniu), **zawsze przerywa** zamiast klikać na ślepo.
   - Ostateczne kliknięcie `Potwierdź i przejdź dalej` może nastąpić wyłącznie wtedy, gdy tryb `auto_confirm` jest włączony **jednocześnie** w regule na stronie oraz w popupie wtyczki.
4. **Brak danych osobowych w logach, testach i zrzutach ekranu:**
   - W zgłaszanych Issue i PR-ach zawsze zamazuj numer PKK, PESEL, ciasteczka oraz tokeny (`gdext_...`, `gds_...`).

---

## 2. Wymagania i konfiguracja środowiska lokalnego

- **Go 1.27.5+** (`go version`)
- **Docker + Docker Compose** (do uruchomienia lokalnego PostgreSQL 16 i Redisa 7)
- **Node.js 18+** *(opcjonalnie — do szybkiej walidacji składni JS w `extension/`)*
- **Chrome / Brave / Edge lub Firefox** (do testowania wtyczki MV3)

### Krok po kroku

1. Zrób **Fork** repozytorium na GitHubie i sklonuj go lokalnie:
   ```bash
   git clone https://github.com/<twoj-nick>/godriving.git
   cd godriving
   ```
2. Uruchom zależności (PostgreSQL + Redis):
   ```bash
   make deps
   ```
3. (Opcjonalnie) skopiuj `.env.example` do `.env` i dostosuj zmienne.
4. Uruchom backend Go:
   ```bash
   make dev
   ```
   Aplikacja będzie dostępna pod `http://localhost:8080`.
5. Załaduj wtyczkę `extension/` w przeglądarce (`chrome://extensions` → Tryb dewelopera → Załaduj rozpakowane → katalog `extension/`).

---

## 3. Uruchamianie testów przed wysłaniem PR

Przed otwarciem Pull Requesta upewnij się, że przechodzą wszystkie sprawdzenia:

```bash
# Formatowanie kodu Go
gofmt -w .

# Testy jednostkowe z race detectorem
go test -v -race ./...

# Kompilacja binarki
go build ./...

# Walidacja składni skryptów wtyczki
node --check extension/background.js extension/content.js extension/popup.js
```

> Testy jednostkowe w `internal/engine` i `internal/web` działają bez uruchomionego PostgreSQL ani Redisa (używają interfejsów ze `store/interfaces.go` i lekkich fake'ów w pamięci), więc uruchomisz je w sekundę.

---

## 4. Gdzie najłatwiej pomóc? (Obszary i pomysły na PR)

### Wtyczka przeglądarkowa (`extension/`)
- **Pełny przepływ formularza `/reservation` (`content.js`):** automatyczne przejście początkowych kroków Angulara (wybór PKK + wybranego ośrodka WORD) zanim rozwinie się lista dni.
- **Tryb przełożenia istniejącego egzaminu (`/cases`):** obsługa przycisku `Zmień termin` → `Zmień termin rezerwacji` (dla osób, które mają już opłacony egzamin i szukają wcześniejszego terminu).
- **Przechwytywanie `reservation_id`:** obserwowanie odpowiedzi `POST /bknd/exam/api/v1/Reservations/create` (np. przez bezpieczny hook w kontekście strony), aby zawsze uruchamiać ~45-sekundową weryfikację w `background.js`.
- **Weryfikacja DOM na żywym portalu:** jeśli `info-kierowca.pl` zmieni nazwy przycisków lub strukturę Angular Material, aktualizacje selektorów wraz z opisem zmiany są na wagę złota.

### Backend Go (`internal/`)
- **Ochrona przed zatruwaniem cache’a (*anti-poisoning*):** reputacja wtyczek lub potwierdzanie podejrzanych/nietypowych wyników z 2 niezależnych węzłów, żeby złośliwy klient nie mógł wstrzykiwać fałszywych terminów.
- **Rate-limiting endpointów publicznych:** ograniczenie liczby prób logowania/rejestracji per IP (np. w Redisie).
- **Testy integracyjne PostgreSQL + Redis:** pakiet testów uruchamiany z flagą `-tags=integration` (np. w GitHub Actions).
- **Metryki i obserwowalność:** endpoint `/metrics` (Prometheus) pokazujący liczbę podłączonych wtyczek, czas świeżości najpopularniejszych WORD-ów i skuteczność kolejki FIFO.
- **Powiadomienia Web Push (VAPID) / Email:** dodatkowe kanały obok `ntfy.sh` i Telegrama.

### Frontend (`internal/web/templates/`)
- **Filtrowanie WORD-ów po województwach** i szybki podgląd ostatnich zmian terminów dla danego miasta.
- **Lepszy onboarding:** wizualna instrukcja krok po kroku parowania wtyczki bezpośrednio w panelu użytkownika.

---

## 5. Jak zgłaszać błędy i otwierać Pull Requesty

1. **Twórz małą gałąź pod jedną zmianę:**
   ```bash
   git checkout -b feat/cases-reschedule-support
   ```
2. **Pisz jasne komunikaty commitów** (np. `feat(extension): handle /cases reschedule flow`, `fix(engine): release claim lock on WS disconnect`).
3. **Dodaj lub zaktualizuj testy** dla każdej zmiany logiki w `internal/engine`, `internal/hub`, `internal/store` lub `internal/web`.
4. **W opisie PR uwzględnij:**
   - jaki problem rozwiązujesz i jak to działa,
   - czy zmiana była testowana na żywym `info-kierowca.pl` czy wyłącznie na testach jednostkowych / mockach,
   - potwierdzenie, że zmiana nie narusza zasad Zero-Trust (sekcja 1).

Jeśli masz pomysł na większą funkcję (np. zmianę schematu bazy albo protokołu WebSocket), otwórz najpierw krótkie **Issue**, żebyśmy przedyskutowali podejście zanim napiszesz kod.

Dzięki za pomoc w budowaniu darmowej alternatywy dla wszystkich zdających! 🚗
