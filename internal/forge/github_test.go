package forge

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// fakeGitHub が、ステータスの代わりに取る値。
const (
	drop     = -1 // つながらない
	hang     = -2 // 期限が来るまで返事をしない
	hangBody = -3 // ヘッダーだけを返し、期限が来るまで本文を返さない
)

// fakeGitHub は、api.github.com の代わりに答える transport。
type fakeGitHub struct {
	repo, org, user, issue int           // インストールの問い合わせ 3 つと、トークンの発行に返すステータス
	header                 http.Header   // すべての応答に付ける
	token                  string        // 発行するトークン
	requests               []string      // 届いた要求のパス
	wait                   time.Duration // 最後の要求の、期限までの残り。期限が無ければ 0
}

func (g *fakeGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.github.com" {
		return nil, fmt.Errorf("テストの外への要求: %s", req.URL)
	}
	g.requests = append(g.requests, req.URL.Path)
	g.wait = 0
	if deadline, ok := req.Context().Deadline(); ok {
		g.wait = time.Until(deadline)
	}

	status, body := g.user, `{"id": 7}`
	switch {
	case strings.HasPrefix(req.URL.Path, "/repos/"):
		status = g.repo
	case strings.HasPrefix(req.URL.Path, "/orgs/"):
		status = g.org
	case strings.HasPrefix(req.URL.Path, "/app/installations/"):
		status = g.issue
		body = fmt.Sprintf(`{"token": %q, "expires_at": %q}`, g.token, time.Now().Add(time.Hour).Format(time.RFC3339))
	}
	res := &http.Response{Header: g.header.Clone(), Body: io.NopCloser(strings.NewReader(body)), Request: req}
	if res.Header == nil {
		res.Header = http.Header{}
	}
	switch status {
	case drop:
		return nil, errors.New("connection refused")
	case hang:
		<-req.Context().Done()
		return nil, req.Context().Err()
	case hangBody:
		status = http.StatusOK
		res.Body = io.NopCloser(hangingBody{req.Context()})
	}
	res.StatusCode, res.Status = status, fmt.Sprintf("%d %s", status, http.StatusText(status))
	return res, nil
}

// take は、前に呼んでから届いた要求の数を返す。
func (g *fakeGitHub) take() int {
	n := len(g.requests)
	g.requests = nil
	return n
}

type hangingBody struct{ ctx context.Context }

func (b hangingBody) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

var testPrivateKey = sync.OnceValue(func() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
})

// useFakeGitHub は、GitHub への通信を g に向け、空のキャッシュと、github.com の <owner>/repo への Plan を作る関数を返す。
// http.DefaultTransport を替えるので、並列に走らせない。
func useFakeGitHub(t *testing.T, g *fakeGitHub) (*tokencache.Cache, func(owner string) *Plan) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := http.DefaultTransport
	http.DefaultTransport = g
	t.Cleanup(func() { http.DefaultTransport = old })

	cache, err := tokencache.New()
	if err != nil {
		t.Fatal(err)
	}
	c := newTestCharacter(t)
	c.Forges["github.com"].PrivateKey = testPrivateKey()
	return cache, func(owner string) *Plan {
		return Resolve(c, remote.Target{Host: "github.com", Owner: owner, Repo: "repo"})
	}
}

// App の無い owner では、2 回目からは問い合わせない。
func TestEnvRemembersNoApp(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 404, user: 404}
	cache, plan := useFakeGitHub(t, g)
	for i, want := range []int{3, 0} {
		env, err := plan("owner").Env(t.Context(), cache)
		if err == nil || !strings.Contains(err.Error(), "https://github.com/apps/koto/installations/new") {
			t.Errorf("%d 回目: Env() error = %v", i+1, err)
		}
		if env["GH_TOKEN"] != BlockedToken || env["GIT_AUTHOR_NAME"] != "koto[bot]" {
			t.Errorf("%d 回目: Env() = %v", i+1, env)
		}
		if got := g.take(); got != want {
			t.Errorf("%d 回目: 問い合わせ = %d 回, want %d 回", i+1, got, want)
		}
	}
}

// 応答が無ければ、残りの問い合わせを続けずに戻り、2 回目からは問い合わせない。App が無いとは見なさない。
func TestEnvRemembersUnreachable(t *testing.T) {
	tests := []struct {
		name string
		g    fakeGitHub
		want int // 1 回目の要求の数
	}{
		{"つながらない", fakeGitHub{repo: drop}, 1},
		{"返事をしない", fakeGitHub{repo: hang}, 1},
		{"本文を返さない", fakeGitHub{repo: hangBody}, 1},
		{"404・404 の後でつながらない", fakeGitHub{repo: 404, org: 404, user: drop}, 3},
		{"404・404 の後で返事をしない", fakeGitHub{repo: 404, org: 404, user: hang}, 3},
		{"500 の後でつながらない", fakeGitHub{repo: 500, org: drop}, 2},
		{"発行でつながらない", fakeGitHub{repo: 200, issue: drop}, 2},
		{"発行で返事をしない", fakeGitHub{repo: 200, issue: hang}, 2},
		{"発行で本文を返さない", fakeGitHub{repo: 200, issue: hangBody}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache, plan := useFakeGitHub(t, &tt.g)
			for i, want := range []int{tt.want, 0} {
				ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
				defer cancel()
				env, err := plan("owner").Env(ctx, cache)
				var unreachable *UnreachableError
				if !errors.As(err, &unreachable) || !strings.Contains(err.Error(), "秒待った") || !strings.Contains(err.Error(), "HTTPS_PROXY") {
					t.Errorf("%d 回目: Env() error = %v, want UnreachableError", i+1, err)
				} else if remembered := !unreachable.At.IsZero(); remembered != (i == 1) {
					t.Errorf("%d 回目: 覚え書きから返した = %v: %v", i+1, remembered, err)
				}
				if env["GH_TOKEN"] != BlockedToken {
					t.Errorf("%d 回目: GH_TOKEN = %q", i+1, env["GH_TOKEN"])
				}
				if got := tt.g.take(); got != want {
					t.Errorf("%d 回目: 要求 = %d 回, want %d 回", i+1, got, want)
				}
			}
		})
	}
}

// 応答のある失敗は、長く待たないので覚えない。直し方は、ステータスだけでは分からないものに添える。
func TestEnvDoesNotRememberAnsweredFailure(t *testing.T) {
	limited := http.Header{"X-Ratelimit-Limit": {"60"}, "X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"9999999999"}}
	tests := []struct {
		name   string
		status int
		header http.Header
		want   string
	}{
		{"401", 401, nil, "時計がずれている"},
		{"403", 403, nil, "回数の制限か、App が止められている"},
		{"回数の制限の 403", 403, limited, "回数の制限か、App が止められている"},
		{"429", 429, nil, "回数の制限か、App が止められている"},
		{"500", 500, nil, "500"},
		{"502", 502, nil, "502"},
	}
	check := func(t *testing.T, g *fakeGitHub, wants ...string) {
		t.Helper()
		cache, plan := useFakeGitHub(t, g)
		for i := range 2 {
			_, err := plan("owner").Env(t.Context(), cache)
			for _, want := range wants {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%d 回目: Env() error = %v, want %q を含むエラー", i+1, err, want)
				}
			}
			if g.take() == 0 {
				t.Errorf("%d 回目: 問い合わせなかった", i+1)
			}
		}
	}
	for _, tt := range tests {
		t.Run("問い合わせの "+tt.name, func(t *testing.T) {
			check(t, &fakeGitHub{repo: tt.status, org: tt.status, user: tt.status, header: tt.header}, "調べられない", tt.want)
		})
		t.Run("発行の "+tt.name, func(t *testing.T) {
			check(t, &fakeGitHub{repo: 200, issue: tt.status, header: tt.header}, "installation access token を取れない", tt.want)
		})
	}
	t.Run("一部だけの 502", func(t *testing.T) {
		check(t, &fakeGitHub{repo: 502, org: 404, user: 404}, "調べられない")
	})
	t.Run("発行の 404", func(t *testing.T) {
		check(t, &fakeGitHub{repo: 200, issue: 404}, "installation access token を取れない")
	})
}

// リポジトリから引けなくても、org に App があればトークンを取れる。取れたものはキャッシュから出す。
func TestEnvIssuesToken(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	for i, want := range []int{3, 0} {
		env, err := plan("owner").Env(t.Context(), cache)
		if err != nil || env["GH_TOKEN"] != "ghs-new" {
			t.Errorf("%d 回目: GH_TOKEN = %q, %v", i+1, env["GH_TOKEN"], err)
		}
		if got := g.take(); got != want {
			t.Errorf("%d 回目: 要求 = %d 回, want %d 回", i+1, got, want)
		}
	}
}

// 認証が要る操作は、覚え書きを読まずに問い合わせる。取れたトークンは、覚え書きより先に使われる。
func TestNeedsTokenIgnoresMark(t *testing.T) {
	calls := map[string]func(*Plan, context.Context, *tokencache.Cache) error{
		"Token": func(p *Plan, ctx context.Context, cache *tokencache.Cache) error {
			_, err := p.Token(ctx, cache)
			return err
		},
		"NeedsToken": func(p *Plan, ctx context.Context, cache *tokencache.Cache) error {
			p.NeedsToken = true
			_, err := p.Env(ctx, cache)
			return err
		},
	}
	for name, call := range calls {
		for _, repo := range []int{404, drop} {
			t.Run(fmt.Sprint(name, repo), func(t *testing.T) {
				g := &fakeGitHub{repo: repo, org: 404, user: 404, issue: 201, token: "ghs-new"}
				cache, plan := useFakeGitHub(t, g)
				if err := call(plan("owner"), t.Context(), cache); err == nil {
					t.Fatal("前提: 1 回目は失敗する")
				}
				if g.take(); call(plan("owner"), t.Context(), cache) == nil || g.take() == 0 {
					t.Error("覚え書きを信じて、問い合わせなかった")
				}

				// 失敗したことは、手元の操作のために覚えている。
				if _, err := plan("owner").Env(t.Context(), cache); err == nil || g.take() != 0 {
					t.Errorf("手元の操作が問い合わせた: %v", err)
				}

				g.repo = 200
				if err := call(plan("owner"), t.Context(), cache); err != nil {
					t.Error(err)
				}
				if env, err := plan("owner").Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-new" {
					t.Errorf("取れた後の Env() = %q, %v", env["GH_TOKEN"], err)
				}
			})
		}
	}
}

// 手元の操作は短く、認証が要る操作は長く待つ。setup の使う AppClient には期限を付けない。
func TestTokenWait(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 404, user: 404}
	cache, plan := useFakeGitHub(t, g)
	check := func(name string, want time.Duration) {
		t.Helper()
		if g.take() == 0 {
			t.Errorf("%s: 問い合わせなかった", name)
		}
		if g.wait > want || g.wait < want-2*time.Second {
			t.Errorf("%s: 期限までの残り = %v, want ほぼ %v", name, g.wait, want)
		}
	}
	plan("local").Env(t.Context(), cache)
	check("Env", localWait)
	p := plan("gh")
	p.NeedsToken = true
	p.Env(t.Context(), cache)
	check("NeedsToken の Env", authWait)
	plan("token").Token(t.Context(), cache)
	check("Token", authWait)

	cl, err := AppClient(p.Forge)
	if err != nil {
		t.Fatal(err)
	}
	cl.Apps.Get(t.Context(), "")
	check("AppClient", 0)
}

// 覚え書きは owner ごとで、ほかの owner には効かない。
func TestMarkIsPerOwner(t *testing.T) {
	g := &fakeGitHub{repo: drop, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	if _, err := plan("alice").Env(t.Context(), cache); err == nil {
		t.Fatal("前提: alice は届かない")
	}
	g.repo = 200
	if env, err := plan("bob").Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-new" {
		t.Errorf("bob の Env() = %q, %v", env["GH_TOKEN"], err)
	}
}

// キャッシュに書けなくても、取れたトークンを使う。
func TestEnvUsesTokenWithoutCache(t *testing.T) {
	g := &fakeGitHub{repo: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	// 置き場のディレクトリと同じ名前のファイルがあると、書き込みは失敗する。
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "narikiri", "koto")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "github.com"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cache.Put("koto", "github.com", "owner", "x", time.Now().Add(time.Hour)); err == nil {
		t.Fatal("前提: キャッシュに書けない")
	}
	if env, err := plan("owner").Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-new" {
		t.Errorf("Env() = %q, %v", env["GH_TOKEN"], err)
	}
}

// 空のトークンは、用意できなかったものとして扱い、理由を返す。
func TestEmptyTokenIsError(t *testing.T) {
	g := &fakeGitHub{repo: 200, issue: 201}
	cache, plan := useFakeGitHub(t, g)
	env, err := plan("owner").Env(t.Context(), cache)
	if err == nil || env["GH_TOKEN"] != BlockedToken {
		t.Errorf("Env() = %q, %v, want 塞いだ値とエラー", env["GH_TOKEN"], err)
	}
	if token, err := plan("owner").Token(t.Context(), cache); err == nil {
		t.Errorf("Token() = %q, want エラー", token)
	}

	g.take()
	p := plan("owner")
	p.Target.Owner = ""
	if _, err := p.Token(t.Context(), cache); err == nil || g.take() != 0 {
		t.Errorf("owner が空の Token() error = %v, want 問い合わせずにエラー", err)
	}
}
