// Package config は config.yaml の読み書きを扱う。
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
	"github.com/outsider-science-lab/narikiri/internal/xdg"
)

// Kind はフォージの種類。
type Kind string

const (
	KindGitHubApp Kind = "github-app"
	KindForgejo   Kind = "forgejo"
)

// Identity は git のコミット名義。
type Identity struct {
	Name  string `yaml:"name"`
	Email string `yaml:"email"`
}

func (i Identity) IsZero() bool { return i.Name == "" && i.Email == "" }

// Forge は1ホストぶんの設定。Kind によって使うフィールドが変わる。
type Forge struct {
	Kind Kind `yaml:"kind"`

	// KindGitHubApp
	AppID      int64  `yaml:"app_id,omitempty"`
	ClientID   string `yaml:"client_id,omitempty"`
	Slug       string `yaml:"slug,omitempty"`
	BotUserID  int64  `yaml:"bot_user_id,omitempty"`
	PrivateKey string `yaml:"private_key,omitempty"` // PEM の中身

	// KindForgejo
	Login  string `yaml:"login,omitempty"`
	UserID int64  `yaml:"user_id,omitempty"`
	Email  string `yaml:"email,omitempty"`
	Token  string `yaml:"token,omitempty"`
}

// Character は1キャラクターぶんの設定。
type Character struct {
	// Name は characters のキー。ファイルには書かず、読むときにキーから埋める。
	Name string `yaml:"-"`
	// FallbackIdentity は origin がフォージでないリポジトリで使う名義。
	// どのフォージの名義を借りるかではなく、値そのものを書く。
	FallbackIdentity Identity          `yaml:"fallback_identity"`
	Forges           map[string]*Forge `yaml:"forges"`
}

// Config は設定ファイル全体。
type Config struct {
	Characters map[string]*Character `yaml:"characters"`

	path string // 読み込み元。--config で変えられるのでエラーに添える
}

// Identity は指定ホストの名義を返す。ホストが設定に無ければ FallbackIdentity。
func (c *Character) Identity(host string) Identity {
	f := c.Forges[host]
	if f == nil {
		return c.FallbackIdentity
	}
	switch f.Kind {
	case KindGitHubApp:
		return Identity{
			Name:  f.Slug + "[bot]",
			Email: fmt.Sprintf("%d+%s[bot]@users.noreply.github.com", f.BotUserID, f.Slug),
		}
	case KindForgejo:
		return Identity{Name: f.Login, Email: f.Email}
	}
	return c.FallbackIdentity
}

// DefaultPath は設定ファイルの既定の置き場。$XDG_CONFIG_HOME か ~/.config の下。
func DefaultPath() (string, error) {
	base, err := xdg.ConfigHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "narikiri", "config.yaml"), nil
}

// Load は設定ファイルを読む。読む前に、所有者以外から触れる状態でないか検査する
// （トークンと秘密鍵が入っているため）。緩ければエラーで止める。直すのは
// narikiri の役目ではない（chmod / icacls で直す。ssh-keygen が既存の鍵を
// 直さないのと同じで、直す役は別の道具に任せる）。
func Load(path string) (*Config, error) {
	if path == "" {
		return nil, errors.New("設定ファイルのパスが決まらない（--config で渡す）")
	}
	if err := secretfile.Check(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return readConfig(path)
}

func readConfig(path string) (*Config, error) {
	buf, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("設定が無い（%s）", path)
		}
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(buf, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg.path = path
	return &cfg, nil
}

// LoadOrEmpty は設定ファイルを読み、まだ無ければ空の Config を返す（setup が使う）。
//
// 「無い」以外のエラーはそのまま返して止める。他のコマンドと同じ（Load を直接呼ぶ
// のと同じ挙動）。読めなかった設定を空と見なして書き戻すと、このファイルにしか
// 無いトークンと秘密鍵を消してしまう。緩い設定も直さない（chmod / icacls で直す）。
// 逃げ道は config.yaml を消して setup で作り直すこと（Check は無いファイルを
// 対象外にするので通る）。
func LoadOrEmpty(path string) (*Config, error) {
	cfg, err := Load(path)
	if err == nil {
		return cfg, nil
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		return &Config{Characters: map[string]*Character{}}, nil
	}
	return nil, err
}

// Character は名前でキャラクターを引く。
func (cfg *Config) Character(name string) (*Character, error) {
	c := cfg.Characters[name]
	if c == nil {
		return nil, fmt.Errorf("キャラクター %q の設定が無い%s", name, cfg.source())
	}
	c.Name = name
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("characters.%s: %w", name, err)
	}
	return c, nil
}

// Names はキャラクター名をソートして返す。
func (cfg *Config) Names() []string {
	names := make([]string, 0, len(cfg.Characters))
	for name := range cfg.Characters {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// source は読み込み元をエラーに添える形にする。メモリ上で組んだ Config では空。
func (cfg *Config) source() string {
	if cfg.path == "" {
		return ""
	}
	return "（" + cfg.path + "）"
}

func (c *Character) validate() error {
	if c.FallbackIdentity.IsZero() {
		return fmt.Errorf("fallback_identity が空（`narikiri setup %s --name <name> --email <email>` で書く）", c.Name)
	}
	for host, f := range c.Forges {
		switch f.Kind {
		case KindGitHubApp:
			if f.AppID == 0 || f.PrivateKey == "" || f.Slug == "" || f.BotUserID == 0 {
				return fmt.Errorf("forges.%s: app_id / private_key / slug / bot_user_id が要る（`narikiri setup %s --host %s`）", host, c.Name, host)
			}
		case KindForgejo:
			if f.Login == "" || f.Email == "" || f.Token == "" {
				return fmt.Errorf("forges.%s: login / email / token が要る（`narikiri setup %s --host %s`）", host, c.Name, host)
			}
		default:
			return fmt.Errorf("forges.%s: 未知の kind %q", host, f.Kind)
		}
	}
	return nil
}

// Save は設定ファイルを書き戻す。トークンと秘密鍵が入っているので 0600 で書く。
func (cfg *Config) Save(path string) error {
	buf, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := secretfile.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return secretfile.Write(path, buf)
}

// NormalizePEM は秘密鍵を yaml.v3 が `|` のリテラルブロックで書き出す形に揃える。
// 改行を \n にし、末尾の改行をちょうど1つにする（0個だと `|-`、2個以上だと `|+` になる）。
func NormalizePEM(pem string) string {
	pem = strings.ReplaceAll(pem, "\r\n", "\n")
	pem = strings.ReplaceAll(pem, "\r", "\n")
	return strings.TrimRight(pem, "\n") + "\n"
}
