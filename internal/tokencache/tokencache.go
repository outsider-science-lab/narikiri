// Package tokencache は、失効するトークンをレポジトリの外に永続化する。
//
// GitHub App の installation access token は1時間で切れる。全マシンへ同期される
// conf レポジトリではなく XDG のキャッシュディレクトリに置く。
package tokencache

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
	"github.com/outsider-science-lab/narikiri/internal/xdg"
)

// margin は「まだ使える」と見なす残り時間の下限。
const margin = 5 * time.Minute

// entry はキャッシュファイルの中身。人ではなく機械が読むだけなので JSON。
type entry struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Cache は <root>/<character>/<host>/<key>.json にトークンを置く。
type Cache struct {
	root string
}

// New はキャッシュの置き場を決める。$XDG_CACHE_HOME か ~/.cache の下。
func New() (*Cache, error) {
	base, err := xdg.CacheHome()
	if err != nil {
		return nil, err
	}
	return &Cache{root: filepath.Join(base, "narikiri")}, nil
}

// path はトークンの置き場を返す。key（owner）は URL から来るので、区切り文字を許すと
// ほかのキャラクターやホストのトークンを指せてしまう。
func (c *Cache) path(character, host, key string) (string, error) {
	if key == "" || strings.ContainsAny(key, `/\:`) {
		return "", fmt.Errorf("トークンのキャッシュのキーに使えない: %q", key)
	}
	return filepath.Join(c.root, character, host, key+".json"), nil
}

// Get は有効期限に margin 以上の余裕があるトークンを返す。無ければ空文字。
func (c *Cache) Get(character, host, key string) string {
	path, err := c.path(character, host, key)
	if err != nil {
		return ""
	}
	buf, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var e entry
	if err := json.Unmarshal(buf, &e); err != nil {
		return ""
	}
	if time.Until(e.ExpiresAt) <= margin {
		return ""
	}
	return e.Token
}

// Put はトークンを保存する。書き込みは一時ファイル + rename で行う
// （並行セッションが同じキャッシュを読むので、中途半端な内容を見せない）。
func (c *Cache) Put(character, host, key, token string, expiresAt time.Time) error {
	path, err := c.path(character, host, key)
	if err != nil {
		return err
	}
	if err := secretfile.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}

	buf, err := json.Marshal(entry{Token: token, ExpiresAt: expiresAt})
	if err != nil {
		return err
	}
	return secretfile.Write(path, buf)
}

// Clear はキャッシュを消す（setup がトークンを取り直すときに使う）。
func (c *Cache) Clear(character string) error {
	err := os.RemoveAll(filepath.Join(c.root, character))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
