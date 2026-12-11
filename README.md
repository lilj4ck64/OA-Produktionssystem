# OA-Satzsystem

Das OA-Satzsystem erzeugt aus wissenschaftlichen Publikationen im
BITS-2.2-XML-Format ein Print-PDF, ein Web-PDF und ein EPUB.

## Schnellstart

1. Passendes Paket unter
   [Releases](https://github.com/lilj4ck64/OA-Produktionssystem/releases)
   herunterladen und entpacken.
2. `OA-Satzsystem` beziehungsweise `OA-Satzsystem.exe` starten.
3. Projektordner auswählen oder eine Projekt-ZIP importieren.
4. Ausgabeformate wählen und den Build starten.
5. Ergebnisse in der Vorschau prüfen.

Die lokale Anwendung speichert Publikationen im Ordner `Outputs` und
vollständige Protokolle im Ordner `Log` neben der Anwendung. Die Release-Pakete
enthalten alle benötigten Werkzeuge; Go und Java müssen nicht separat
installiert werden.

Caddy-Konfiguration und interne Zertifikatsdaten liegen im Ordner `server`
neben den Programmen. Beim Löschen des Anwendungsordners werden sie mit
entfernt. Extern konfigurierte TLS-Dateien bleiben an ihrem Speicherort.

Ein vollständiges Beispiel liegt unter `Example/Musterbuch`.

## Projektstruktur

Projektordner und XML-Datei müssen denselben Namen haben:

```text
Musterbuch/
├── Strukturierte_Daten/
│   └── Musterbuch.xml
└── Media/
    └── Images/
```

Beim Import werden die Struktur sowie – sofern installiert – die
BITS-2.2-DTD und `Schema/schematron.sch` geprüft. Strukturfehler verhindern den
Import. XML-Validierungsfehler zeigt die GUI an; nach Bestätigung kann das
Projekt dennoch gebaut werden.

## Kommandozeile

```text
oa validate <projekt>
oa build <projekt> --format <format> [--format <format> ...] [--output <ordner>]
oa gui
oa serve [--listen <loopback-adresse:port>]
oa server <init|user|tls|start|certificate>
```

Unterstützte Formate: `print-pdf`, `web-pdf`, `epub`.

Beispiel:

```powershell
oa build Example/Musterbuch --format print-pdf --format web-pdf --format epub
```

Ohne `--output` schreibt die CLI in den zentralen Ordner `Outputs` neben der
Anwendung. `oa help` zeigt die Befehlsübersicht.

## Netzwerkserver

`oa serve` stellt die ZIP-basierte Oberfläche nur lokal auf
`127.0.0.1:8080` bereit. Für einen geschützten Server im privaten Netz enthält
das Release Caddy als HTTPS-Proxy:

```text
oa server init
oa server user add anna
oa server start
```

Standardmäßig ist der Server anschließend unter `https://oa-satzsystem`
vorgesehen. Dafür müssen DNS-Auflösung und Vertrauen in Caddys internes
Stammzertifikat durch die zuständige Administration eingerichtet werden. Für
den regulären Betrieb kann stattdessen ein vorhandenes Zertifikat konfiguriert
werden:

```text
oa server tls provided --name oa-satzsystem.example.org --cert server-chain.pem --key server-key.pem
oa server start
```

Nur Port 443 ist für Clients erforderlich. Der Server akzeptiert Projekte als
ZIP und stellt Ergebnisse sowie Logs zum Download bereit.

## Entwicklung

Voraussetzungen: Go gemäß `go.mod` und JDK 21.

```powershell
cd java-toolchain
.\gradlew.bat syncRuntimeLibs jlinkRuntime syncBitsDtd
cd ..
go run ./cmd/oa gui
```

Unter Linux und macOS wird `./gradlew` verwendet. Konzept, Architektur,
Technologieentscheidungen und Build-Workflows beschreibt
[ANALYSE.md](ANALYSE.md).

## Lizenz

Copyright (C) 2021 HTWK Leipzig, Projekt OA-STRUKTKOMM

Veröffentlicht unter der GNU General Public License Version 3. Siehe
[LICENSE](LICENSE).
