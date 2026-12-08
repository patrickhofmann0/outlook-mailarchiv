# Offene Anforderungen

Ergebnis der Code-Reviews. Jeder Punkt beschreibt das erwartete Verhalten und ein Abnahmekriterium.
Priorität: **Hoch** = vor Mehrbenutzerbetrieb mit gegenseitig nicht vertrauenswürdigen Benutzern, **Mittel** = Robustheit, **Optional** = Härtung.

## A1 – Passwortwechsel darf einen Admin-Reset nicht überschreiben (Mittel)

- Der Passwortwechsel (`handleChangePassword`) setzt den neuen Hash nur, wenn der zuvor geprüfte alte Hash noch unverändert in der Datenbank steht (Bedingung im `UPDATE`).
- Bei einem Konflikt bricht der Request ab; `must_change_password` und `reset_by_admin_at` bleiben erhalten.
- **Abnahme:** Test mit parallelem Admin-Reset zwischen Prüfung und Schreiben; das Reset-Passwort bleibt gültig, der Benutzer muss es weiterhin ändern.

## A2 – Benutzerlöschung ermittelt Konten unter der Verknüpfungssperre (Mittel)

- Die Kontenliste für `StopAccounts` wird erst ermittelt, nachdem neue Microsoft-Verknüpfungen blockiert sind (gleiche Sperre wie `LinkGuard`).
- Ein während der Löschung abgeschlossener Verknüpfungsvorgang führt nicht zu einem Konto, das ohne Warten auf laufende Jobs gelöscht wird.
- **Abnahme:** Test, in dem eine Verknüpfung parallel zur Benutzerlöschung abgeschlossen wird; es läuft nie ein Job auf einem Konto, das gerade gelöscht wird.

## A3 – Löschungen von Dateien sind wiederholbar (Mittel)

- Fehlgeschlagene Dateilöschungen nach Konto- oder Benutzerlöschung gehen nicht verloren: Die zu löschenden Pfade werden dauerhaft vorgemerkt (z. B. Lösch-Journal) und beim nächsten Start bzw. Sync erneut versucht.
- Die API meldet einen Fehler nur, wenn der Vorgang danach nicht wiederholbar ist.
- Es werden weiterhin nie Verzeichnisse anhand von Namen gelöscht, die anderen Benutzern gehören könnten.
- **Abnahme:** Test mit blockierter Löschung (z. B. fehlende Rechte); nach Behebung entfernt ein Wiederholungslauf die Reste.

## A4 – Verzeichnisnamen sind garantiert eindeutig (Hoch bei Mandantentrennung)

- Eindeutigkeit von `users.fs_name` (global, ohne Beachtung der Groß-/Kleinschreibung) und `accounts.fs_name` (je Benutzer) wird durch die Datenbank erzwungen (z. B. Unique-Index mit `COLLATE NOCASE`) und atomar vergeben.
- Namen werden nicht für ein neues Konto wiederverwendet, solange die Dateien des alten Kontos noch nicht vollständig entfernt sind (siehe A3).
- **Abnahme:** Parallele Anlage gleichnamiger Benutzer/Konten erzeugt nie denselben Pfad; Test gegen Race Conditions.

## A5 – Refresh-Tokens verschlüsselt speichern (Optional)

- `accounts.refresh_token` wird mit einem Schlüssel verschlüsselt, der nicht im Datenvolume liegt (z. B. Docker-Secret oder Umgebungsvariable `TOKEN_KEY`).
- Eine gestohlene Kopie von `archive.db` oder ein Backup allein reicht nicht aus, um Tokens zu verwenden.
- Migration: Vorhandene Klartext-Tokens werden beim Start verschlüsselt. Ohne Schlüssel startet die App weiterhin, warnt aber deutlich.
- Dokumentiert: Geht der Schlüssel verloren, müssen Konten neu verknüpft werden. Der Schlüssel wird separat gesichert.
- **Abnahme:** Test: Token ist in der Datenbank nicht im Klartext lesbar; Sync funktioniert; Migration eines Altbestands.

## A6 – Dokumentierte Grenze der Isolation

- Die README benennt klar: Die Trennung gilt für den Zugriff über die Web-App. Wer das Volume `/data` oder den Host kontrolliert, kann alle `.eml`-Dateien lesen. Der App-Admin kann Passwörter zurücksetzen und sich danach als Benutzer anmelden (transparent für den Benutzer).
- Für strikte Trennung zwischen nicht vertrauenswürdigen Benutzern werden getrennte Instanzen und Volumes empfohlen.
