// Package character は character.yaml の読み書きを扱う。
package character

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

const ConfigName = "character.yaml"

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
	PrivateKey string `yaml:"private_key,omitempty"` // character ディレクトリからの相対パス

	// KindForgejo
	Login     string `yaml:"login,omitempty"`
	UserID    int64  `yaml:"user_id,omitempty"`
	Email     string `yaml:"email,omitempty"`
	TokenFile string `yaml:"token_file,omitempty"` // character ディレクトリからの相対パス
}

// Character は1キャラクターぶんの設定。
type Character struct {
	Name string `yaml:"name"`
	// FallbackIdentity は origin がフォージでないリポジトリで使う名義。
	// どのフォージの名義を借りるかではなく、値そのものを書く。
	FallbackIdentity Identity          `yaml:"fallback_identity"`
	Forges           map[string]*Forge `yaml:"forges"`

	dir string // 設定ファイルの置かれたディレクトリ（相対パス解決用）
}

// Dir は character ディレクトリの絶対パス。
func (c *Character) Dir() string { return c.dir }

// Path は character ディレクトリからの相対パスを絶対パスにする。
func (c *Character) Path(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(c.dir, rel)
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

// Load は dir/<name>/character.yaml を読む。
func Load(charactersDir, name string) (*Character, error) {
	dir := filepath.Join(charactersDir, name)
	path := filepath.Join(dir, ConfigName)

	buf, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("キャラクター %q の設定が無い（%s）", name, path)
		}
		return nil, err
	}

	var c Character
	if err := yaml.Unmarshal(buf, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.dir = dir
	if c.Name == "" {
		c.Name = name
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Character) validate() error {
	if c.FallbackIdentity.IsZero() {
		return errors.New("fallback_identity が空（フォージでない origin で使う名義を書く）")
	}
	for host, f := range c.Forges {
		switch f.Kind {
		case KindGitHubApp:
			if f.AppID == 0 || f.PrivateKey == "" || f.Slug == "" || f.BotUserID == 0 {
				return fmt.Errorf("forges.%s: app_id / private_key / slug / bot_user_id が要る（`as-character setup %s --host %s`）", host, c.Name, host)
			}
		case KindForgejo:
			if f.Login == "" || f.Email == "" || f.TokenFile == "" {
				return fmt.Errorf("forges.%s: login / email / token_file が要る（`as-character setup %s --host %s`）", host, c.Name, host)
			}
		default:
			return fmt.Errorf("forges.%s: 未知の kind %q", host, f.Kind)
		}
	}
	return nil
}

// Save は character.yaml を書き戻す。
func (c *Character) Save() error {
	buf, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, ConfigName), buf, 0o644)
}

// New は空のキャラクター設定を作る（setup が使う）。
func New(charactersDir, name string) *Character {
	return &Character{
		Name:   name,
		Forges: map[string]*Forge{},
		dir:    filepath.Join(charactersDir, name),
	}
}

// LoadOrNew は既存の設定を読み、無ければ新規に作る。
func LoadOrNew(charactersDir, name string) (*Character, error) {
	c, err := Load(charactersDir, name)
	if err == nil {
		return c, nil
	}
	if _, statErr := os.Stat(filepath.Join(charactersDir, name, ConfigName)); errors.Is(statErr, os.ErrNotExist) {
		return New(charactersDir, name), nil
	}
	return nil, err
}

// List は charactersDir 直下の、設定ファイルを持つディレクトリ名を返す。
func List(charactersDir string) ([]string, error) {
	entries, err := os.ReadDir(charactersDir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(charactersDir, e.Name(), ConfigName)); err != nil {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}
