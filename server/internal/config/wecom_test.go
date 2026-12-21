package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestLoadFromDirReadsWeComSecretKeyFromEnvironment(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "config.yaml", "database:\n  url: postgres://localhost:5432/base?sslmode=disable\n  username: user\n  password: password\njwt:\n  secret: secret\n")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	t.Setenv("APP_ENV", "test")
	t.Setenv("APP_WECOM__SECRET_KEY", base64.StdEncoding.EncodeToString(key))
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := cfg.WeCom.SecretKeyBytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 32 || string(parsed) != string(key) {
		t.Fatalf("parsed key = %v", parsed)
	}
}

func TestLoadFromDirRejectsMalformedWeComSecretKey(t *testing.T) {
	for _, value := range []string{"not-base64", base64.StdEncoding.EncodeToString([]byte("short"))} {
		dir := t.TempDir()
		writeConfig(t, dir, "config.yaml", "database:\n  url: postgres://localhost:5432/base?sslmode=disable\n  username: user\n  password: password\njwt:\n  secret: secret\nwecom:\n  secret_key: "+value+"\n")
		t.Setenv("APP_ENV", "test")
		_, err := LoadFromDir(dir)
		if err == nil || !strings.Contains(err.Error(), "wecom.secret_key must be base64-encoded 32 bytes") {
			t.Fatalf("value %q error = %v", value, err)
		}
	}
}

func TestWeComSecretKeyMayBeEmpty(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "config.yaml", "database:\n  url: postgres://localhost:5432/base?sslmode=disable\n  username: user\n  password: password\njwt:\n  secret: secret\n")
	t.Setenv("APP_ENV", "test")
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.WeCom.SecretKeyBytes(); err == nil {
		t.Fatal("empty key must not decode")
	}
}
