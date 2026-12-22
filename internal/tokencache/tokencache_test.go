package tokencache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// key（owner）に区切り文字が入っていても、ほかのキャラクターやホストのトークンには届かない。
func TestKeyStaysInsideHost(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	if err := c.Put("ren", "github.com", "alice", "ghs-ren", expires); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get("ren", "github.com", "alice"); got != "ghs-ren" {
		t.Fatalf("前提が崩れている。Get() = %q", got)
	}
	for _, key := range []string{"../../ren/github.com/alice", `..\..\ren\github.com\alice`, ""} {
		if got, _ := c.Get("koto", "github.com", key); got != "" {
			t.Errorf("Get(koto, %q) = %q, want 空", key, got)
		}
		if err := c.Put("koto", "github.com", key, "ghs-koto", expires); err == nil {
			t.Errorf("Put(koto, %q) が書き込んだ", key)
		}
		if err := c.PutMark("koto", "github.com", key, Mark{Kind: NoApp, At: time.Now()}); err == nil {
			t.Errorf("PutMark(koto, %q) が書き込んだ", key)
		}
	}
	if got, _ := c.Get("ren", "github.com", "alice"); got != "ghs-ren" {
		t.Errorf("ren のトークンが書き換わった: %q", got)
	}
}

// 覚え書きは、決まった長さのあいだだけ使う。時計がずれて未来の時刻になったものや、読めないものは使わない。
func TestGetMark(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.GetMark("koto", "github.com", "owner"); ok {
		t.Error("覚え書きが無いのに返した")
	}
	tests := []struct {
		name string
		kind MarkKind
		age  time.Duration
		want bool
	}{
		{"App が無い", NoApp, 0, true},
		{"App が無い・期限の前", NoApp, NoAppTTL - time.Minute, true},
		{"App が無い・期限切れ", NoApp, NoAppTTL, false},
		{"届かない", Unreachable, 0, true},
		{"届かない・期限切れ", Unreachable, UnreachableTTL, false},
		{"未来の時刻", NoApp, -time.Minute, false},
		{"知らない種類", "other", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := c.PutMark("koto", "github.com", "owner", Mark{tt.kind, time.Now().Add(-tt.age)}); err != nil {
				t.Fatal(err)
			}
			m, ok := c.GetMark("koto", "github.com", "owner")
			if ok != tt.want || ok && m.Kind != tt.kind {
				t.Errorf("GetMark() = %+v, %v, want %v", m, ok, tt.want)
			}
		})
	}

	path, err := c.markPath("koto", "github.com", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, ok := c.GetMark("koto", "github.com", "owner"); ok {
		t.Errorf("壊れた覚え書きを返した: %+v", m)
	}
}

// 覚え書きはトークンと別のファイルに置く。Clear では両方消え、ほかのキャラクターのものは残る。
func TestClearRemovesMarks(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"koto", "ren"} {
		if err := c.Put(name, "github.com", "owner", "ghs-"+name, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := c.PutMark(name, "github.com", "owner", Mark{Kind: NoApp, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if got, _ := c.Get(name, "github.com", "owner"); got != "ghs-"+name {
			t.Errorf("覚え書きを書いた後の Get(%s) = %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(c.root, "koto", "github.com", "marks", "owner.json")); err != nil {
		t.Error(err)
	}
	if err := c.Clear("koto"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.GetMark("koto", "github.com", "owner"); ok {
		t.Error("Clear の後に koto の覚え書きが残っている")
	}
	if got, err := c.Get("koto", "github.com", "owner"); got != "" || err != nil {
		t.Errorf("Clear の後の Get(koto) = %q, %v, want 空", got, err)
	}
	if _, ok := c.GetMark("ren", "github.com", "owner"); !ok {
		t.Error("ren の覚え書きまで消えた")
	}
}
