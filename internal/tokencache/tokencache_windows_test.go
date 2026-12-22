package tokencache

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"

	"github.com/outsider-science-lab/narikiri/internal/secretfile"
)

// トークンと覚え書きのどちらを先に書いても、ホストのディレクトリは、親の緩い許可を継承しない。
func TestHostDirIsProtected(t *testing.T) {
	writes := map[string]func(*Cache) error{
		"トークン": func(c *Cache) error {
			return c.Put("koto", "github.com", "owner", "ghs-koto", time.Now().Add(time.Hour))
		},
		"覚え書き": func(c *Cache) error {
			return c.PutMark("koto", "github.com", "owner", Mark{Kind: NoApp, At: time.Now()})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			c, err := New()
			if err != nil {
				t.Fatal(err)
			}
			character := filepath.Join(c.root, "koto")
			if err := os.MkdirAll(character, 0o700); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("icacls", character, "/grant", "*S-1-1-0:(OI)(CI)F").CombinedOutput(); err != nil {
				t.Fatalf("icacls: %v: %s", err, out)
			}
			if err := write(c); err != nil {
				t.Fatal(err)
			}
			if err := secretfile.Check(filepath.Join(character, "github.com")); err != nil {
				t.Error(err)
			}
		})
	}
}

// 別のプロセスがファイルを置き換えている一瞬の共有違反は、読み直して越える。読めないままなら、
// 「無い」とは言わずにエラーを返す。
func TestGetWhileLocked(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Put("koto", "github.com", "owner", "ghs-koto", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(c.root, "koto", "github.com", "owner.json"))
	if err != nil {
		t.Fatal(err)
	}
	lock := func() windows.Handle {
		h, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0) // 共有しない
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	h := lock()
	got, err := c.Get("koto", "github.com", "owner")
	windows.CloseHandle(h)
	if got != "" || err == nil {
		t.Errorf("読めないままの Get() = %q, %v, want エラー", got, err)
	}

	// 仮想の時計を使い、読み直しを待っている間に必ず放されるようにする。
	synctest.Test(t, func(t *testing.T) {
		h := lock()
		time.AfterFunc(5*time.Millisecond, func() { windows.CloseHandle(h) })
		got, err := c.Get("koto", "github.com", "owner")
		if got != "ghs-koto" || err != nil {
			t.Errorf("すぐに放されたときの Get() = %q, %v", got, err)
		}
	})
}
