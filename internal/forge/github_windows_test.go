package forge

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"

	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// トークンのファイルを別のプロセスが置き換えている間は、共有違反で読めない。
// トークンはあるはずなので、覚え書きを信じて塞がずに、問い合わせる。
func TestEnvIgnoresMarkWhileTokenIsLocked(t *testing.T) {
	g := &fakeGitHub{repo: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
		if err := cache.Put("koto", "github.com", "owner", "ghs-cached", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := cache.PutMark("koto", "github.com", "owner", tokencache.Mark{Kind: tokencache.NoApp, At: time.Now()}); err != nil {
			t.Fatal(err)
		}

		path, err := windows.UTF16PtrFromString(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "narikiri", "koto", "github.com", "owner.json"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0) // 共有しない
		if err != nil {
			t.Fatal(err)
		}
		env, err := plan("owner").Env(t.Context(), cache)
		windows.CloseHandle(h)
		if err != nil || env["GH_TOKEN"] != "ghs-new" {
			t.Errorf("読めない間の Env() = %q, %v, want 取り直したトークン", env["GH_TOKEN"], err)
		}

		if env, err := plan("owner").Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-cached" {
			t.Errorf("読めるようになった後の Env() = %q, %v", env["GH_TOKEN"], err)
		}
	})
}
