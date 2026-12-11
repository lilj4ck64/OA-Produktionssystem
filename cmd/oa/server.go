package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"oa-satzsystem/internal/gui"
	"oa-satzsystem/internal/serverproxy"
)

func runProtectedServerCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printServerUsage(stderr)
		return exitUsage
	}
	root, err := findApplicationRoot()
	if err != nil {
		fmt.Fprintf(stderr, "Anwendungsressourcen nicht gefunden: %v\n", err)
		return exitFailure
	}
	paths, err := serverproxy.DefaultPaths(root)
	if err != nil {
		fmt.Fprintf(stderr, "Serverkonfiguration fehlgeschlagen: %v\n", err)
		return exitFailure
	}
	switch args[0] {
	case "init":
		return runServerInit(args[1:], paths, stdout, stderr)
	case "user":
		return runServerUser(args[1:], paths, stdout, stderr)
	case "tls":
		return runServerTLS(args[1:], paths, stdout, stderr)
	case "start":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "Verwendung: oa server start")
			return exitUsage
		}
		return runServerStart(paths, stdout, stderr)
	case "certificate":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "Verwendung: oa server certificate")
			return exitUsage
		}
		config, err := serverproxy.Load(paths)
		if err != nil {
			fmt.Fprintf(stderr, "Zertifikat bestimmen: %v\n", err)
			return exitFailure
		}
		certificate := config.TLS.Certificate
		if config.TLSMode() == serverproxy.TLSInternal {
			certificate = serverproxy.RootCertificate(paths)
		}
		if _, err := os.Stat(certificate); err != nil {
			fmt.Fprintf(stderr, "Zertifikat ist noch nicht vorhanden; den Server einmal starten: %v\n", err)
			return exitFailure
		}
		fmt.Fprintln(stdout, certificate)
		return exitOK
	default:
		fmt.Fprintf(stderr, "Unbekannter Serverbefehl: %s\n", args[0])
		printServerUsage(stderr)
		return exitUsage
	}
}

func printServerUsage(w io.Writer) {
	fmt.Fprintln(w, "Verwendung:")
	fmt.Fprintln(w, "  oa server init [--name HOSTNAME]")
	fmt.Fprintln(w, "  oa server user add NAME")
	fmt.Fprintln(w, "  oa server user password NAME")
	fmt.Fprintln(w, "  oa server user remove NAME")
	fmt.Fprintln(w, "  oa server user list")
	fmt.Fprintln(w, "  oa server tls provided --name DOMAIN --cert DATEI --key DATEI")
	fmt.Fprintln(w, "  oa server tls internal [--name HOSTNAME]")
	fmt.Fprintln(w, "  oa server tls show")
	fmt.Fprintln(w, "  oa server start")
	fmt.Fprintln(w, "  oa server certificate")
}

func runServerTLS(args []string, paths serverproxy.Paths, stdout, stderr io.Writer) int {
	config, err := serverproxy.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "TLS konfigurieren: %v\n", err)
		return exitFailure
	}
	if len(args) == 1 && args[0] == "show" {
		fmt.Fprintf(stdout, "Modus: %s\nHostname: %s\n", config.TLSMode(), config.Hostname)
		if config.TLSMode() == serverproxy.TLSProvided {
			fmt.Fprintf(stdout, "Zertifikat: %s\nPrivater Schlüssel: %s\n", config.TLS.Certificate, config.TLS.PrivateKey)
		}
		return exitOK
	}
	if len(args) == 0 || (args[0] != "internal" && args[0] != "provided") {
		fmt.Fprintln(stderr, "Verwendung: oa server tls <internal|provided|show> [Optionen]")
		return exitUsage
	}
	mode := args[0]
	options, err := parseServerOptions(args[1:])
	if err != nil {
		fmt.Fprintf(stderr, "TLS konfigurieren: %v\n", err)
		return exitUsage
	}
	if mode == "internal" {
		for key := range options {
			if key != "--name" {
				fmt.Fprintf(stderr, "TLS konfigurieren: Option %s ist für internal nicht erlaubt\n", key)
				return exitUsage
			}
		}
		hostname := config.Hostname
		if value, ok := options["--name"]; ok {
			hostname, err = serverproxy.NormalizeHostname(value)
			if err != nil {
				fmt.Fprintf(stderr, "TLS konfigurieren: %v\n", err)
				return exitUsage
			}
		}
		config.Hostname = hostname
		config.TLS = serverproxy.TLSConfig{Mode: serverproxy.TLSInternal}
	} else {
		for _, required := range []string{"--name", "--cert", "--key"} {
			if strings.TrimSpace(options[required]) == "" {
				fmt.Fprintf(stderr, "TLS konfigurieren: %s fehlt\n", required)
				return exitUsage
			}
		}
		if len(options) != 3 {
			fmt.Fprintln(stderr, "TLS konfigurieren: erlaubt sind nur --name, --cert und --key")
			return exitUsage
		}
		hostname, err := serverproxy.NormalizeHostname(options["--name"])
		if err != nil || !strings.Contains(hostname, ".") {
			fmt.Fprintln(stderr, "TLS konfigurieren: --name muss ein vollständiger Domainname sein")
			return exitUsage
		}
		certificate, err := filepath.Abs(options["--cert"])
		if err != nil {
			fmt.Fprintf(stderr, "TLS konfigurieren: Zertifikatspfad: %v\n", err)
			return exitFailure
		}
		privateKey, err := filepath.Abs(options["--key"])
		if err != nil {
			fmt.Fprintf(stderr, "TLS konfigurieren: Schlüsselpfad: %v\n", err)
			return exitFailure
		}
		if filepath.Clean(certificate) == filepath.Clean(privateKey) {
			fmt.Fprintln(stderr, "TLS konfigurieren: Zertifikat und privater Schlüssel müssen getrennte Dateien sein")
			return exitUsage
		}
		for label, path := range map[string]string{"Zertifikat": certificate, "privater Schlüssel": privateKey} {
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() {
				fmt.Fprintf(stderr, "TLS konfigurieren: %s ist keine lesbare reguläre Datei: %s\n", label, path)
				return exitFailure
			}
		}
		config.Hostname = hostname
		config.TLS = serverproxy.TLSConfig{Mode: serverproxy.TLSProvided, Certificate: certificate, PrivateKey: privateKey}
	}
	if err := serverproxy.Save(paths, config); err != nil {
		fmt.Fprintf(stderr, "TLS konfigurieren: %v\n", err)
		return exitFailure
	}
	fmt.Fprintf(stdout, "TLS-Modus %q für https://%s wurde gespeichert.\n", config.TLSMode(), config.Hostname)
	return exitOK
}

func parseServerOptions(args []string) (map[string]string, error) {
	options := make(map[string]string)
	for index := 0; index < len(args); index++ {
		key, value := args[index], ""
		if strings.Contains(key, "=") {
			parts := strings.SplitN(key, "=", 2)
			key, value = parts[0], parts[1]
		} else {
			if index+1 >= len(args) {
				return nil, fmt.Errorf("Wert nach %s fehlt", key)
			}
			index++
			value = args[index]
		}
		if !strings.HasPrefix(key, "--") || strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("ungültige Option %q", key)
		}
		if _, exists := options[key]; exists {
			return nil, fmt.Errorf("Option %s wurde mehrfach angegeben", key)
		}
		options[key] = value
	}
	return options, nil
}

func runServerInit(args []string, paths serverproxy.Paths, stdout, stderr io.Writer) int {
	hostname := "oa-satzsystem"
	if len(args) == 2 && args[0] == "--name" {
		hostname = args[1]
	} else if len(args) == 1 && strings.HasPrefix(args[0], "--name=") {
		hostname = strings.TrimPrefix(args[0], "--name=")
	} else if len(args) != 0 {
		fmt.Fprintln(stderr, "Verwendung: oa server init [--name HOSTNAME]")
		return exitUsage
	}
	normalized, err := serverproxy.NormalizeHostname(hostname)
	if err != nil {
		fmt.Fprintf(stderr, "Ungültiger Hostname: %v\n", err)
		return exitUsage
	}
	if _, err := os.Stat(paths.ConfigFile); err == nil {
		fmt.Fprintf(stderr, "Server ist bereits eingerichtet: %s\n", paths.ConfigFile)
		return exitFailure
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "Serverkonfiguration prüfen: %v\n", err)
		return exitFailure
	}
	config := serverproxy.DefaultConfig()
	config.Hostname = normalized
	if err := serverproxy.Save(paths, config); err != nil {
		fmt.Fprintf(stderr, "Server einrichten: %v\n", err)
		return exitFailure
	}
	fmt.Fprintf(stdout, "Server für https://%s eingerichtet.\n", normalized)
	fmt.Fprintf(stdout, "Konfiguration: %s\n", paths.ConfigFile)
	fmt.Fprintln(stdout, "Jetzt mindestens einen Benutzer anlegen: oa server user add NAME")
	return exitOK
}

func runServerUser(args []string, paths serverproxy.Paths, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "list" {
		config, err := serverproxy.Load(paths)
		if err != nil {
			fmt.Fprintf(stderr, "Benutzer auflisten: %v\n", err)
			return exitFailure
		}
		for _, name := range serverproxy.Usernames(config) {
			fmt.Fprintln(stdout, name)
		}
		return exitOK
	}
	if len(args) != 2 || (args[0] != "add" && args[0] != "password" && args[0] != "remove") {
		fmt.Fprintln(stderr, "Verwendung: oa server user <add|password|remove|list> [NAME]")
		return exitUsage
	}
	action, username := args[0], args[1]
	if err := serverproxy.ValidateUsername(username); err != nil {
		fmt.Fprintf(stderr, "Ungültiger Benutzername: %v\n", err)
		return exitUsage
	}
	config, err := serverproxy.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "Benutzer verwalten: %v\n", err)
		return exitFailure
	}
	_, exists := config.Users[username]
	if action == "remove" {
		if !exists {
			fmt.Fprintf(stderr, "Benutzer %q existiert nicht.\n", username)
			return exitFailure
		}
		delete(config.Users, username)
		if err := serverproxy.Save(paths, config); err != nil {
			fmt.Fprintf(stderr, "Benutzer entfernen: %v\n", err)
			return exitFailure
		}
		fmt.Fprintf(stdout, "Benutzer %q wurde entfernt.\n", username)
		if len(config.Users) == 0 {
			fmt.Fprintln(stdout, "Der Server startet erst wieder, nachdem ein Benutzer angelegt wurde.")
		}
		return exitOK
	}
	if action == "add" && exists {
		fmt.Fprintf(stderr, "Benutzer %q existiert bereits; Passwort mit 'oa server user password %s' ändern.\n", username, username)
		return exitFailure
	}
	if action == "password" && !exists {
		fmt.Fprintf(stderr, "Benutzer %q existiert nicht; zuerst mit 'oa server user add %s' anlegen.\n", username, username)
		return exitFailure
	}
	caddyPath, err := serverproxy.FindCaddy()
	if err != nil {
		fmt.Fprintf(stderr, "Caddy fehlt: %v\n", err)
		return exitFailure
	}
	hash, err := serverproxy.HashPassword(caddyPath, os.Stdin, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "\nPasswort konnte nicht gespeichert werden: %v\n", err)
		return exitFailure
	}
	config.Users[username] = hash
	if err := serverproxy.Save(paths, config); err != nil {
		fmt.Fprintf(stderr, "Benutzer speichern: %v\n", err)
		return exitFailure
	}
	if action == "add" {
		fmt.Fprintf(stdout, "Benutzer %q wurde angelegt.\n", username)
	} else {
		fmt.Fprintf(stdout, "Passwort für %q wurde geändert.\n", username)
	}
	return exitOK
}

func runServerStart(paths serverproxy.Paths, stdout, stderr io.Writer) int {
	config, err := serverproxy.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "Server starten: %v\n", err)
		return exitFailure
	}
	if len(config.Users) == 0 {
		fmt.Fprintln(stderr, "Server starten: mindestens einen Benutzer mit 'oa server user add NAME' anlegen")
		return exitFailure
	}
	caddyPath, err := serverproxy.FindCaddy()
	if err != nil {
		fmt.Fprintf(stderr, "Server starten: %v\n", err)
		return exitFailure
	}
	root, err := findApplicationRoot()
	if err != nil {
		fmt.Fprintf(stderr, "Anwendungsressourcen nicht gefunden: %v\n", err)
		return exitFailure
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Fprintf(stdout, "Geschützter OA-Server wird unter https://%s gestartet.\n", config.Hostname)
	fmt.Fprintf(stdout, "TLS-Modus: %s\n", config.TLSMode())
	fmt.Fprintln(stdout, "Nur Caddy ist im Netzwerk erreichbar; der OA-Server bleibt auf 127.0.0.1:8080.")
	err = serverproxy.Run(ctx, caddyPath, paths, config, stdout, stderr, func(runCtx context.Context) error {
		return gui.RunServer(runCtx, root, "127.0.0.1:8080", stdout)
	})
	if err != nil {
		fmt.Fprintf(stderr, "Server fehlgeschlagen: %v\n", err)
		return exitFailure
	}
	return exitOK
}
