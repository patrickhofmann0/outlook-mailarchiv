# 📬 Outlook-Mailarchiv

Extrem schlankes, selbst gehostetes E-Mail-Archiv für **persönliche Microsoft-Konten** (Outlook.com, Hotmail, Live).
Eine einzelne Go-Binary mit eingebettetem React-Frontend, SQLite-Volltextsuche (FTS5) und den Original-`.eml`-Dateien auf der Festplatte.

- **RAM:** typisch < 20 MB im Leerlauf, Ziel < 60 MB im Betrieb, läuft mit hartem Limit von 128 MB
- **Image:** ca. 19 MB, `linux/amd64` und `linux/arm64` (Synology, Raspberry Pi, …)
- **Mehrere Benutzer**, jeder mit eigenen, voneinander getrennten Microsoft-Konten und Archiven
- **Ordnerweise Synchronisation** per Microsoft Graph Delta-Queries – ohne Spam, Papierkorb, Entwürfe und Postausgang
- **Volltextsuche** mit Teilwort-Suche (Prefix), Filter nach Konto und Ordner

## Schnellstart

1. Microsoft-App registrieren und `CLIENT_ID` notieren (siehe unten).
2. `docker-compose.yml` anpassen (`image:` auf dein GitHub-Repo und `CLIENT_ID`).
3. Starten:
   ```bash
   docker compose up -d
   ```
4. `http://<host>:8095` öffnen. Der **erste Benutzer, der sich einrichtet, wird Administrator**. Der Admin legt weitere Benutzer an. Neue Benutzer müssen beim ersten Login ein eigenes Passwort festlegen.
5. In der Seitenleiste **„+ Konto hinzufügen“** wählen und den angezeigten Code auf der Microsoft-Seite eingeben.
6. Anschließend erscheint der **Ordnerbaum** deines Postfachs. Wähle die Ordner, die archiviert werden sollen, und klicke **„Speichern & synchronisieren“**. Erst dann startet die erste Synchronisation.

## Microsoft-App registrieren (CLIENT_ID)

1. Öffne das [Microsoft Entra Admin Center](https://entra.microsoft.com) → **Identität → Anwendungen → App-Registrierungen → Neue Registrierung**
   (alternativ: <https://portal.azure.com> → *App-Registrierungen*). Ein kostenloses Microsoft-Konto genügt.
2. **Name:** z. B. `Mailarchiv`.
3. **Unterstützte Kontotypen:** *„Nur persönliche Microsoft-Konten“* (für `AUTHORITY=consumers`, Standard). Für Arbeits-/Schulkonten zusätzlich *„Konten in einem beliebigen Organisationsverzeichnis und persönliche Microsoft-Konten“* wählen und `AUTHORITY=common` setzen.
4. Umleitungs-URI leer lassen → **Registrieren**.
5. Links **Authentifizierung** → ganz unten **„Öffentliche Clientflows zulassen“ = Ja** → Speichern. (Pflicht für den Device-Code-Flow!)
6. Links **API-Berechtigungen → Berechtigung hinzufügen → Microsoft Graph → Delegierte Berechtigungen**: `Mail.Read`, `User.Read`, `offline_access` (meist ist `User.Read` schon gesetzt). Es ist kein Admin-Consent nötig.
7. Auf der **Übersicht**-Seite die **Anwendungs-(Client-)ID** kopieren → als `CLIENT_ID` verwenden.

> Es wird nur **lesender** Zugriff (`Mail.Read`) angefordert. Es wird kein Client-Secret benötigt.

## Konfiguration (Umgebungsvariablen)

| Variable | Standard | Beschreibung |
|---|---|---|
| `CLIENT_ID` | – | **Pflicht.** Client-ID deiner Entra-App. |
| `AUTHORITY` | `consumers` | `consumers`, `common` oder `organizations`. |
| `ADMIN_PASSWORD` | – | Optional. Einrichtungsschlüssel: Wenn gesetzt, muss er bei der **Erst-Einrichtung** (Anlegen des Admins) eingegeben werden. Verhindert, dass Fremde den Admin-Zugang übernehmen, solange noch niemand eingerichtet ist. |
| `SYNC_INTERVAL_MIN` | `15` | Synchronisationsintervall in Minuten. |
| `DATA_DIR` | `/data` | Datenverzeichnis. |
| `LISTEN_ADDR` | `:8080` | Listen-Adresse im Container. |
| `MEM_LIMIT_MB` | `64` | Weiches Go-Speicherlimit (GC arbeitet früher). Ignoriert, wenn `GOMEMLIMIT` gesetzt ist. |

## Benutzer, Rechte und Vertrauensmodell

- Jeder Benutzer sieht und verwaltet **nur seine eigenen** Microsoft-Konten und Mails. Der Administrator verwaltet Benutzer (anlegen, löschen, Passwort zurücksetzen), hat in der Oberfläche aber **keinen Zugriff auf fremde Mails**. Auch der Sync-Status (Konto, Ordner, Zähler) ist nur für den Eigentümer sichtbar.
- **Wichtig – Grenzen dieses Schutzes:**
  - Der Admin kann das Passwort eines Benutzers zurücksetzen und sich danach als dieser Benutzer anmelden. Dem Benutzer wird das deshalb transparent gemacht: Er muss beim nächsten Login sofort ein neues Passwort festlegen (dabei werden alle seine Sitzungen beendet), sieht „Passwort am … vom Administrator zurückgesetzt“ und der Hinweis bleibt im Benutzermenü stehen.
  - Wer Zugriff auf den Docker-Host bzw. das Volume `/data` hat, kann alle `.eml`-Dateien lesen und die **unverschlüsselt** gespeicherten Refresh-Tokens verwenden.
  - Betreibe die Instanz daher nur mit Personen, denen du als Betreiber vertraust (z. B. Familie).
- Ein Passwortwechsel beendet alle anderen Sitzungen des Benutzers.
- **Konto oder Benutzer löschen:** Ein laufender Sync dieses Kontos wird abgebrochen, bevor gelöscht wird. IDs werden nie wiederverwendet.
- Der Button „Jetzt synchronisieren“ startet nur die **eigenen** Konten (höchstens einmal alle 30 Sekunden).

## Ordnerauswahl

Pro Microsoft-Konto legst du fest, welche Outlook-Ordner synchronisiert werden (Seitenleiste → *verwalten* → **Ordner**).

- Ein Klick auf einen übergeordneten Ordner wählt alle Unterordner mit aus oder ab. Einzelne Unterordner lassen sich danach wieder umstellen.
- **Spam, Gelöschte Elemente, Entwürfe und Postausgang** (samt Unterordnern) sind fest ausgeschlossen.
- **Neue Ordner**, die du später in Outlook anlegst, übernehmen die Einstellung ihres übergeordneten Ordners (oberste Ebene: wird synchronisiert).
- **Abgewählte Ordner:** Bereits archivierte Mails bleiben erhalten und durchsuchbar, es kommen nur keine neuen hinzu. Wählst du den Ordner später wieder an, werden fehlende Mails nachgeholt.
- Verschiebst du eine Mail in einen nicht synchronisierten Ordner, bleibt sie im Archiv (mit dem neuen Ordnernamen) und gilt nicht als gelöscht.

## Daten, Dateistruktur & Backup

```
/data/archive.db            SQLite: Benutzer, Konten, Tokens, Ordner, Metadaten, FTS5-Index
/data/eml/<benutzer>/<mail@adresse>/<Outlook-Ordner>/<Unterordner…>/YYYY-MM/YYYY-MM-DD_HHMM_<Betreff>_<hash8>.eml
```

Beispiel:

```
/data/eml/patrick/max@outlook.de/Posteingang/Rechnungen/2024-11/2024-11-03_1432_Rechnung November_3f9a1c0e.eml
```

- Die Ordnerstruktur entspricht deinem Postfach. Wird in Outlook ein Ordner umbenannt oder eine Mail verschoben, zieht der nächste Sync die Dateien entsprechend nach.
- Namen werden für SMB/Windows/macOS bereinigt (`\ / : * ? " < > |` → `_`), gekürzt (kompatibel mit verschlüsselten Synology-Freigaben) und bei Kollisionen mit ` (2)` eindeutig gemacht. Datum und Uhrzeit folgen der Zeitzone `TZ`.
- Die `.eml`-Dateien sind unverändert (Original von Microsoft Graph) und lassen sich direkt mit Thunderbird, Outlook usw. öffnen.
- Im Postfach gelöschte Mails bleiben im zuletzt bekannten Ordner liegen und sind in der Datenbank als „gelöscht“ markiert.
- ⚠️ **Dateien nicht manuell umbenennen oder verschieben:** Die Datenbank ist die Quelle für die Pfade. Lesen und Kopieren (Backup) ist unproblematisch.
- Ältere Ablagen (`eml/<konto-id>/…`) werden beim ersten Sync automatisch in die neue Struktur verschoben.
- **Ausfallsicher:** Jede Verschiebung wird zuerst in der Datenbank vermerkt (Journal). Bricht der Container mittendrin ab oder schlägt eine Verschiebung fehl, wird sie beim nächsten Sync automatisch vollendet bzw. wiederholt.
- Benutzerverzeichnisse mit rein numerischen Namen bekommen das Präfix `u_`.

Zum Sichern genügt es, den Ordner `/data` zu kopieren (am besten bei gestopptem Container).
⚠️ Die Refresh-Tokens liegen **unverschlüsselt** in `archive.db`. Schütze das Volume entsprechend.

## Synology NAS (Container Manager)

1. **Container Manager** (DSM 7.2+) installieren. Ordner `docker/mailarchiv/data` in *File Station* anlegen.
2. **Projekt → Erstellen**: Pfad `docker/mailarchiv` wählen, die angepasste `docker-compose.yml` einfügen (Image auf `ghcr.io/<owner>/<repo>:latest`, `CLIENT_ID` setzen).
   Ist das Repository privat, vorher unter *Registrierung* bzw. per SSH `docker login ghcr.io` mit einem GitHub-Token (`read:packages`) ausführen. Einfacher: Das Paket in GitHub auf **public** stellen.
3. Falls es Schreibrechte-Probleme gibt, in der Compose-Datei `user: "<UID>:<GID>"` des Synology-Benutzers setzen (per SSH: `id <benutzer>`).
4. Starten, dann `http://<NAS-IP>:8095` öffnen.
5. Für Zugriff von außen: **Reverse Proxy** (DSM → Anmeldeportal → Erweitert) mit HTTPS verwenden. Das Session-Cookie wird dann automatisch als `Secure` gesetzt (`X-Forwarded-Proto: https`). **Stelle die App nie ungeschützt per HTTP ins Internet.**

## Funktionsweise

- **Ordner:** Alle Ordner inkl. Unterordner werden über `/me/mailFolders` ermittelt. Junk-E-Mail, Gelöschte Elemente, Entwürfe und Postausgang (samt Unterordnern) werden anhand der Well-known-Namen ausgeschlossen. Von den übrigen Ordnern werden nur die von dir gewählten synchronisiert.
- **Delta-Sync:** Pro Ordner wird eine Delta-Query mit `ImmutableId` genutzt. Folgeläufe übertragen nur Änderungen. Wird eine Mail verschoben, wird nur ihr Ordnername aktualisiert.
- **Gelöschte Mails:** Verschwindet eine Mail im Postfach (gelöscht, in Papierkorb/Spam verschoben), **bleibt sie im Archiv** und wird als „gelöscht“ markiert (filterbar). Dafür prüft der Sync nach jedem Lauf per Graph, wo eine fehlende Mail jetzt liegt. Das gilt auch nach einem abgelaufenen Delta-Token (Vollabgleich) und beim erneuten Anwählen eines Ordners.
- **Parser:** Ein eigener Streaming-MIME-Parser liest Anhänge nie vollständig in den Speicher. PDF-Texte werden nicht indiziert.
- **Suche:** `rechn` findet „Rechnung“. `"exakte phrase"` sucht eine Phrase. Umlaute und Akzente werden normalisiert (`marz` findet „März“).
- **HTML-Mails** werden in einem `<iframe sandbox="">` mit strikter CSP angezeigt. Externe Bilder sind standardmäßig blockiert (Button „Externe Bilder laden“). Links in HTML-Mails sind dadurch nicht anklickbar.

## Offene Anforderungen

Noch nicht umgesetzte Punkte (Robustheit, Mandantentrennung, Token-Verschlüsselung) stehen in [docs/offene-anforderungen.md](docs/offene-anforderungen.md).

## CI/CD

`.github/workflows/docker-publish.yml` führt bei jedem Push auf `main` und bei Tags `v*` zuerst `go vet` und `go test` aus und baut danach ein Multi-Arch-Image (`linux/amd64`, `linux/arm64`), das nach `ghcr.io/<owner>/<repo>` gepusht wird (`latest`, Versions-Tags, Commit-SHA). Es werden keine zusätzlichen Secrets benötigt. Nach dem ersten Lauf ggf. unter *Packages → Package settings* die Sichtbarkeit auf **public** stellen.

## Entwicklung

```bash
# Frontend
cd web && npm install && npm run dev        # Dev-Server, proxyt /api auf :8080
npm run format                               # Prettier (CI prüft mit format:check)
npm test                                     # Frontend-Tests (Vitest)

# Backend (Go 1.26+)
cd web && npm run build                      # schreibt nach internal/web/dist
DATA_DIR=./data LISTEN_ADDR=:8080 CLIENT_ID=<id> go run ./cmd/mailarchiv
go test ./...

# Image lokal
docker build -t mailarchiv .
```
