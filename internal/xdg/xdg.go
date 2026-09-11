// Package xdg は設定・キャッシュの置き場を OS を問わず一貫させる。
//
// os.UserConfigDir / os.UserCacheDir は Windows では %AppData% / %LocalAppData% を返し、
// XDG_CONFIG_HOME / XDG_CACHE_HOME を見ない。narikiri は fgj・git 本体と同様、OS を問わず
// これらの環境変数（無ければ ~/.config, ~/.cache）を見る。
package xdg

import (
	"os"
	"path/filepath"
)

// ConfigHome は $XDG_CONFIG_HOME（無ければ ~/.config）を返す。
func ConfigHome() (string, error) {
	return dir("XDG_CONFIG_HOME", ".config")
}

// CacheHome は $XDG_CACHE_HOME（無ければ ~/.cache）を返す。
func CacheHome() (string, error) {
	return dir("XDG_CACHE_HOME", ".cache")
}

func dir(env, fallback string) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback), nil
}
