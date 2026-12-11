// Package serverproxy manages the authenticated TLS proxy in front of the
// loopback-only OA server.
package serverproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const defaultHostname = "oa-satzsystem"

var (
	hostnameLabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	usernamePattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

const (
	TLSInternal = "internal"
	TLSProvided = "provided"
)

type TLSConfig struct {
	Mode        string `json:"mode"`
	Certificate string `json:"certificate,omitempty"`
	PrivateKey  string `json:"privateKey,omitempty"`
}

// Config contains only public settings and one-way password hashes. It is
// still stored with owner-only permissions because hashes must not be exposed
// unnecessarily.
type Config struct {
	Hostname string            `json:"hostname"`
	Users    map[string]string `json:"users"`
	TLS      TLSConfig         `json:"tls"`
}

// Paths contains the persistent files owned by the integrated server mode.
type Paths struct {
	Directory       string
	ConfigFile      string
	GeneratedConfig string
	CaddyData       string
	CaddyConfig     string
}

func DefaultPaths(applicationRoot string) (Paths, error) {
	root, err := filepath.Abs(applicationRoot)
	if err != nil {
		return Paths{}, fmt.Errorf("Anwendungsordner bestimmen: %w", err)
	}
	directory := filepath.Join(root, "server")
	return Paths{
		Directory:       directory,
		ConfigFile:      filepath.Join(directory, "server-config.json"),
		GeneratedConfig: filepath.Join(directory, "Caddyfile.generated"),
		CaddyData:       filepath.Join(directory, "caddy-data"),
		CaddyConfig:     filepath.Join(directory, "caddy-config"),
	}, nil
}

func DefaultConfig() Config {
	return Config{Hostname: defaultHostname, Users: make(map[string]string), TLS: TLSConfig{Mode: TLSInternal}}
}

func NormalizeHostname(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || len(value) > 253 || strings.HasSuffix(value, ".") {
		return "", fmt.Errorf("Hostname %q ist ungültig", value)
	}
	for _, label := range strings.Split(value, ".") {
		if !hostnameLabelPattern.MatchString(label) {
			return "", fmt.Errorf("Hostname %q ist ungültig; jedes Segment darf nur Buchstaben, Ziffern und innere Bindestriche enthalten", value)
		}
	}
	return value, nil
}

func ValidateUsername(value string) error {
	if !usernamePattern.MatchString(value) {
		return fmt.Errorf("Benutzername %q ist ungültig; erlaubt sind Buchstaben, Ziffern, Punkt, Unterstrich und Bindestrich (maximal 64 Zeichen)", value)
	}
	return nil
}

func (c Config) Validate() error {
	hostname, err := NormalizeHostname(c.Hostname)
	if err != nil {
		return err
	}
	if hostname != c.Hostname {
		return errors.New("Hostname muss normalisiert in Kleinbuchstaben gespeichert sein")
	}
	if c.Users == nil {
		return errors.New("Benutzerliste fehlt")
	}
	switch c.TLSMode() {
	case TLSInternal:
		if c.TLS.Certificate != "" || c.TLS.PrivateKey != "" {
			return errors.New("interner TLS-Modus darf keine Zertifikatsdateien enthalten")
		}
	case TLSProvided:
		if !strings.Contains(c.Hostname, ".") {
			return errors.New("bereitgestelltes TLS-Zertifikat benötigt einen vollständigen Domainnamen")
		}
		if !filepath.IsAbs(c.TLS.Certificate) || !filepath.IsAbs(c.TLS.PrivateKey) {
			return errors.New("Zertifikat und privater Schlüssel müssen absolute Pfade verwenden")
		}
	default:
		return fmt.Errorf("unbekannter TLS-Modus %q", c.TLS.Mode)
	}
	for username, hash := range c.Users {
		if err := ValidateUsername(username); err != nil {
			return err
		}
		if !strings.HasPrefix(hash, "$argon2id$") || strings.ContainsAny(hash, "\r\n\t ") {
			return fmt.Errorf("Passwort-Hash für %q ist kein gültiger Argon2id-Eintrag", username)
		}
	}
	return nil
}

func (c Config) TLSMode() string {
	if c.TLS.Mode == "" {
		return TLSInternal
	}
	return c.TLS.Mode
}

func Load(paths Paths) (Config, error) {
	content, err := os.ReadFile(paths.ConfigFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("Server ist noch nicht eingerichtet; zuerst 'oa server init' ausführen")
		}
		return Config{}, fmt.Errorf("Serverkonfiguration lesen: %w", err)
	}
	var config Config
	decoder := json.NewDecoder(strings.NewReader(string(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("Serverkonfiguration ist ungültig: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("Serverkonfiguration ist ungültig: zusätzliche Daten nach dem JSON-Dokument")
	}
	if err := config.Validate(); err != nil {
		return Config{}, fmt.Errorf("Serverkonfiguration ist ungültig: %w", err)
	}
	return config, nil
}

func Save(paths Paths, config Config) error {
	if config.TLS.Mode == "" {
		config.TLS.Mode = TLSInternal
	}
	if err := config.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.Directory, 0o700); err != nil {
		return fmt.Errorf("Server-Konfigurationsordner anlegen: %w", err)
	}
	if err := os.Chmod(paths.Directory, 0o700); err != nil {
		return fmt.Errorf("Server-Konfigurationsordner schützen: %w", err)
	}
	content, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("Serverkonfiguration kodieren: %w", err)
	}
	content = append(content, '\n')
	temporary, err := os.CreateTemp(paths.Directory, ".server-config-*.tmp")
	if err != nil {
		return fmt.Errorf("temporäre Serverkonfiguration anlegen: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("Serverkonfiguration schützen: %w", err)
	}
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return fmt.Errorf("Serverkonfiguration schreiben: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("Serverkonfiguration speichern: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("Serverkonfiguration schließen: %w", err)
	}
	if err := os.Rename(temporaryName, paths.ConfigFile); err != nil {
		return fmt.Errorf("Serverkonfiguration veröffentlichen: %w", err)
	}
	return nil
}

func Usernames(config Config) []string {
	names := make([]string, 0, len(config.Users))
	for name := range config.Users {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
