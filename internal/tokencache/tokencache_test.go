package tokencache

import (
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
	if got := c.Get("ren", "github.com", "alice"); got != "ghs-ren" {
		t.Fatalf("前提が崩れている。Get() = %q", got)
	}
	for _, key := range []string{"../../ren/github.com/alice", `..\..\ren\github.com\alice`, ""} {
		if got := c.Get("koto", "github.com", key); got != "" {
			t.Errorf("Get(koto, %q) = %q, want 空", key, got)
		}
		if err := c.Put("koto", "github.com", key, "ghs-koto", expires); err == nil {
			t.Errorf("Put(koto, %q) が書き込んだ", key)
		}
	}
	if got := c.Get("ren", "github.com", "alice"); got != "ghs-ren" {
		t.Errorf("ren のトークンが書き換わった: %q", got)
	}
}
