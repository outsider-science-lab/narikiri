// Package tokencache は、失効するトークンと、取れなかったことの覚え書きをレポジトリの外に永続化する。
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

// MarkKind は、トークンを取れなかった理由のうち、覚えておくものの種類。
type MarkKind string

const (
	NoApp       MarkKind = "no-app"      // App がインストールされていない
	Unreachable MarkKind = "unreachable" // 応答が無かった
)

// 覚えておく長さ。
const (
	NoAppTTL       = 10 * time.Minute
	UnreachableTTL = time.Minute
)

// ttl は k を覚えておく長さ。知らない種類なら 0。
func (k MarkKind) ttl() time.Duration {
	switch k {
	case NoApp:
		return NoAppTTL
	case Unreachable:
		return UnreachableTTL
	}
	return 0
}

// Mark は、トークンを取れなかったことの覚え書き。
type Mark struct {
	Kind MarkKind  `json:"kind"`
	At   time.Time `json:"at"`
}

// Cache は、トークンを <root>/<character>/<host>/<key>.json に、
// 覚え書きを <root>/<character>/<host>/marks/<key>.json に置く。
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

// markPath は覚え書きの置き場を返す。トークンと同じファイルにすると、並行して失敗したプロセスが、
// 取れたばかりのトークンを上書きしてしまう。
func (c *Cache) markPath(character, host, key string) (string, error) {
	path, err := c.path(character, host, key)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "marks", filepath.Base(path)), nil
}

// Get は有効期限に margin 以上の余裕があるトークンを返す。無ければ空文字。
// エラーは、トークンがあるかどうか分からないとき（ファイルはあるのに読めないなど）に返す。
func (c *Cache) Get(character, host, key string) (string, error) {
	path, err := c.path(character, host, key)
	if err != nil {
		return "", err
	}
	buf, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var e entry
	if err := json.Unmarshal(buf, &e); err != nil {
		return "", nil
	}
	if time.Until(e.ExpiresAt) <= margin {
		return "", nil
	}
	return e.Token, nil
}

// readFile は path を読む。Windows では、別のプロセスが置き換えている間だけ共有違反で読めないので、
// 少し待って読み直す。
func readFile(path string) ([]byte, error) {
	for i := 0; ; i++ {
		buf, err := os.ReadFile(path)
		if err == nil || errors.Is(err, os.ErrNotExist) || i == 5 {
			return buf, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Put はトークンを保存する。書き込みは一時ファイル + rename で行う
// （並行セッションが同じキャッシュを読むので、中途半端な内容を見せない）。
func (c *Cache) Put(character, host, key, token string, expiresAt time.Time) error {
	path, err := c.path(character, host, key)
	if err != nil {
		return err
	}
	return write(path, entry{Token: token, ExpiresAt: expiresAt})
}

// GetMark は、まだ覚えておく長さを過ぎていない覚え書きを返す。
// 時計がずれて未来の時刻になったものは、いつまでも残りうるので使わない。
func (c *Cache) GetMark(character, host, key string) (Mark, bool) {
	path, err := c.markPath(character, host, key)
	if err != nil {
		return Mark{}, false
	}
	buf, err := readFile(path)
	if err != nil {
		return Mark{}, false
	}
	var m Mark
	if err := json.Unmarshal(buf, &m); err != nil {
		return Mark{}, false
	}
	if age := time.Since(m.At); age < 0 || age >= m.Kind.ttl() {
		return Mark{}, false
	}
	return m, true
}

// PutMark は覚え書きを保存する。前のものは上書きする。
func (c *Cache) PutMark(character, host, key string, m Mark) error {
	path, err := c.markPath(character, host, key)
	if err != nil {
		return err
	}
	// secretfile.MkdirAll が保護するのは末尾の要素だけなので、トークンを置くディレクトリも名指しする。
	if err := secretfile.MkdirAll(filepath.Dir(filepath.Dir(path))); err != nil {
		return err
	}
	return write(path, m)
}

func write(path string, v any) error {
	if err := secretfile.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	buf, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return secretfile.Write(path, buf)
}

// Clear は、覚え書きも含めてキャッシュを消す（setup がトークンを取り直すときに使う）。
func (c *Cache) Clear(character string) error {
	err := os.RemoveAll(filepath.Join(c.root, character))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
