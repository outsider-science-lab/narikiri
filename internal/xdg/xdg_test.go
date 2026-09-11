package xdg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigHomeUsesEnv(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/custom/path")

	got, err := ConfigHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/custom/path" {
		t.Errorf("ConfigHome() = %q, want %q", got, "/custom/path")
	}
}

func TestConfigHomeFallsBackToHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".config")

	got, err := ConfigHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("ConfigHome() = %q, want %q", got, want)
	}
}

func TestCacheHomeUsesEnv(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/custom/cache")

	got, err := CacheHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/custom/cache" {
		t.Errorf("CacheHome() = %q, want %q", got, "/custom/cache")
	}
}

func TestCacheHomeFallsBackToHome(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "")

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".cache")

	got, err := CacheHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("CacheHome() = %q, want %q", got, want)
	}
}
