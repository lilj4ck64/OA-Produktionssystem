package serverproxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func FindCaddy() (string, error) {
	executable, err := os.Executable()
	if err == nil {
		name := "caddy"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		bundled := filepath.Join(filepath.Dir(executable), name)
		if info, statErr := os.Stat(bundled); statErr == nil && info.Mode().IsRegular() {
			return bundled, nil
		}
	}
	if path, err := exec.LookPath("caddy"); err == nil {
		return path, nil
	}
	return "", errors.New("Caddy wurde weder neben oa noch im PATH gefunden")
}

// HashPassword lets Caddy read the secret directly from the controlling
// terminal. The password is never placed in an argument, environment variable,
// Go string, or application log.
func HashPassword(caddyPath string, stdin io.Reader, stderr io.Writer) (string, error) {
	var output bytes.Buffer
	command := exec.Command(caddyPath, "hash-password", "--algorithm", "argon2id")
	command.Stdin = stdin
	command.Stdout = &output
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("Passwort hashen: %w", err)
	}
	hash := strings.TrimSpace(output.String())
	if !strings.HasPrefix(hash, "$argon2id$") || strings.ContainsAny(hash, "\r\n\t ") {
		return "", errors.New("Caddy hat keinen gültigen Argon2id-Hash ausgegeben")
	}
	return hash, nil
}

func writeCaddyfile(paths Paths, config Config) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if len(config.Users) == 0 {
		return errors.New("mindestens ein Benutzer muss vor dem Serverstart angelegt werden")
	}
	if err := os.MkdirAll(paths.Directory, 0o700); err != nil {
		return fmt.Errorf("Server-Konfigurationsordner anlegen: %w", err)
	}
	if err := os.Chmod(paths.Directory, 0o700); err != nil {
		return fmt.Errorf("Server-Konfigurationsordner schützen: %w", err)
	}
	var content strings.Builder
	content.WriteString("{\n")
	content.WriteString("\tadmin off\n")
	content.WriteString("\tpersist_config off\n")
	content.WriteString("\tauto_https disable_redirects\n")
	if config.TLSMode() == TLSInternal {
		content.WriteString("\tskip_install_trust\n")
	}
	content.WriteString("\tservers {\n")
	content.WriteString("\t\tstrict_sni_host on\n")
	content.WriteString("\t\tmax_header_size 1MB\n")
	content.WriteString("\t}\n")
	content.WriteString("}\n\n")
	content.WriteString("https://" + config.Hostname + " {\n")
	switch config.TLSMode() {
	case TLSInternal:
		content.WriteString("\ttls internal\n")
	case TLSProvided:
		certificate := filepath.ToSlash(config.TLS.Certificate)
		privateKey := filepath.ToSlash(config.TLS.PrivateKey)
		content.WriteString("\ttls " + strconv.Quote(certificate) + " " + strconv.Quote(privateKey) + "\n")
	}
	content.WriteString("\tbasic_auth argon2id {\n")
	for _, username := range Usernames(config) {
		content.WriteString("\t\t" + username + " " + config.Users[username] + "\n")
	}
	content.WriteString("\t}\n")
	content.WriteString("\treverse_proxy 127.0.0.1:8080\n")
	content.WriteString("}\n")
	if err := os.WriteFile(paths.GeneratedConfig, []byte(content.String()), 0o600); err != nil {
		return fmt.Errorf("Caddy-Konfiguration schreiben: %w", err)
	}
	return os.Chmod(paths.GeneratedConfig, 0o600)
}

func caddyEnvironment(paths Paths) ([]string, error) {
	if err := os.MkdirAll(paths.CaddyData, 0o700); err != nil {
		return nil, fmt.Errorf("Caddy-Datenordner anlegen: %w", err)
	}
	if err := os.Chmod(paths.CaddyData, 0o700); err != nil {
		return nil, fmt.Errorf("Caddy-Datenordner schützen: %w", err)
	}
	if err := os.MkdirAll(paths.CaddyConfig, 0o700); err != nil {
		return nil, fmt.Errorf("Caddy-Konfigurationsordner anlegen: %w", err)
	}
	if err := os.Chmod(paths.CaddyConfig, 0o700); err != nil {
		return nil, fmt.Errorf("Caddy-Konfigurationsordner schützen: %w", err)
	}
	return append(os.Environ(),
		"XDG_DATA_HOME="+paths.CaddyData,
		"XDG_CONFIG_HOME="+paths.CaddyConfig,
	), nil
}

func Run(ctx context.Context, caddyPath string, paths Paths, config Config, stdout, stderr io.Writer, backend func(context.Context) error) error {
	if err := writeCaddyfile(paths, config); err != nil {
		return err
	}
	environment, err := caddyEnvironment(paths)
	if err != nil {
		return err
	}
	validate := exec.Command(caddyPath, "validate", "--config", paths.GeneratedConfig, "--adapter", "caddyfile")
	validate.Env = environment
	validate.Stdout = stdout
	validate.Stderr = stderr
	if err := validate.Run(); err != nil {
		return fmt.Errorf("Caddy-Konfiguration prüfen: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := exec.Command(caddyPath, "run", "--config", paths.GeneratedConfig, "--adapter", "caddyfile")
	command.Env = environment
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Start(); err != nil {
		return fmt.Errorf("Caddy starten: %w", err)
	}
	caddyDone := make(chan error, 1)
	go func() {
		caddyDone <- command.Wait()
		cancel()
	}()
	backendDone := make(chan error, 1)
	go func() { backendDone <- backend(runCtx) }()

	var result error
	select {
	case err := <-caddyDone:
		if ctx.Err() == nil {
			if err == nil {
				result = errors.New("Caddy wurde unerwartet beendet")
			} else {
				result = fmt.Errorf("Caddy wurde unerwartet beendet: %w", err)
			}
		}
		cancel()
		<-backendDone
		return result
	case err := <-backendDone:
		if ctx.Err() == nil && err != nil {
			result = err
		}
		cancel()
	}

	if command.Process != nil {
		_ = command.Process.Signal(os.Interrupt)
	}
	select {
	case <-caddyDone:
	case <-time.After(5 * time.Second):
		if command.Process != nil {
			_ = command.Process.Kill()
		}
		<-caddyDone
	}
	return result
}

func RootCertificate(paths Paths) string {
	return filepath.Join(paths.CaddyData, "caddy", "pki", "authorities", "local", "root.crt")
}
