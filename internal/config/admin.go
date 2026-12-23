package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
)

// adminFileName は admin token を置くファイル名。config.yaml と同じディレクトリに置く。
const adminFileName = "admin_config.yaml"

// AdminPath は configPath と同じディレクトリの admin_config.yaml のパスを返す。
//
// admin token はサイト全体を操作できるので、config.yaml には入れない。run のたびに読まずに済み、
// 設定を同期するときに、これだけを外せる。
//
// configPath が空ならエラーにする。そのまま組むと、作業中のディレクトリに token を書いてしまう。
func AdminPath(configPath string) (string, error) {
	if configPath == "" {
		return "", errors.New("設定ファイルのパスが決まらない（--config で渡す）")
	}
	return filepath.Join(filepath.Dir(configPath), adminFileName), nil
}

// adminConfig は admin_config.yaml の中身。
type adminConfig struct {
	AdminTokens map[string]string `yaml:"admin_tokens"` // ホスト → token
}

// readAdmin は admin_config.yaml を読む。まだ無ければ空の設定を返す。
//
// 読めないファイルを空と見なして書き戻すと、そこにしか無い token を消してしまうので、
// 「無い」以外のエラーはそのまま返す（LoadOrEmpty と同じ考え方）。
func readAdmin(path string) (*adminConfig, error) {
	cfg := &adminConfig{AdminTokens: map[string]string{}}
	if err := secretfile.Check(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, err
	}
	buf, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, err
	}
	if err := yaml.Unmarshal(buf, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.AdminTokens == nil {
		cfg.AdminTokens = map[string]string{}
	}
	return cfg, nil
}

// LoadAdminToken は host の admin token を返す。ファイルが無いか、そのホストが無ければ空文字。
func LoadAdminToken(path, host string) (string, error) {
	cfg, err := readAdmin(path)
	if err != nil {
		return "", err
	}
	return cfg.AdminTokens[host], nil
}

// SaveAdminToken は host の admin token を、所有者だけが読める形で書く。ほかのホストの token は残す。
func SaveAdminToken(path, host, token string) error {
	cfg, err := readAdmin(path)
	if err != nil {
		return err
	}
	cfg.AdminTokens[host] = token
	buf, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := secretfile.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return secretfile.Write(path, buf)
}
