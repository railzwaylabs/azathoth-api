package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigFailsClosed(t *testing.T) {
	good := map[string]string{
		"AZ_SERVER_KEY": strings.Repeat("k", 32), "AZ_UNITY_PROJECT_ID": "p", "AZ_UNITY_ENVIRONMENT_ID": "e",
		"AZ_DATABASE_URL": "postgres://x",
	}
	try := func(key, value string) error {
		_, err := loadConfig(func(k string) string {
			if k == key {
				return value
			}
			return good[k]
		})
		return err
	}
	if err := try("", ""); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"AZ_SERVER_KEY": "pendek", "AZ_UNITY_PROJECT_ID": "",
		"AZ_UNITY_ENVIRONMENT_ID": "", "AZ_DATABASE_URL": "", "AZ_TICKET_TTL": "1h", "AZ_SESSION_TTL": "5m"} {
		if try(key, value) == nil {
			t.Errorf("%s=%q harusnya ditolak", key, value)
		}
	}
}

func TestDotEnvDoesNotOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(path, []byte("\ufeff# komentar\r\nAZ_T1=dari file\r\nAZ_T2=\"a=b\"\r\n"), 0o600)
	t.Setenv("AZ_T1", "dari environment")
	t.Setenv("AZ_T2", "")
	os.Unsetenv("AZ_T2")
	if err := loadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AZ_T1") != "dari environment" || os.Getenv("AZ_T2") != "a=b" {
		t.Fatalf("%q %q", os.Getenv("AZ_T1"), os.Getenv("AZ_T2"))
	}
}
