package forge

import (
	"cmp"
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
	"testing/synctest"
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
	repo, org, user, issue int         // インストールの問い合わせ 3 つと、トークンの発行に返すステータス
	header                 http.Header // すべての応答に付ける
	errorBody              string      // 失敗の応答の本文。空なら、GitHub と同じく {"message": "Not Found"} など
	token                  string      // 発行するトークン
	requests               []string    // 届いた要求のパス
	deadlines              []time.Time // 届いた要求の期限。無ければゼロ値
	answered               time.Time   // 最後の要求に答えた時刻
}

func (g *fakeGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "api.github.com" {
		return nil, fmt.Errorf("テストの外への要求: %s", req.URL)
	}
	g.requests = append(g.requests, req.URL.Path)
	deadline, _ := req.Context().Deadline()
	g.deadlines = append(g.deadlines, deadline)
	time.Sleep(time.Millisecond) // 仮想の時計は、待たないと進まない
	g.answered = time.Now()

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
	if status >= 400 {
		body = cmp.Or(g.errorBody, fmt.Sprintf(`{"message": %q}`, http.StatusText(status)))
		res.Body = io.NopCloser(strings.NewReader(body))
	}
	res.StatusCode, res.Status = status, fmt.Sprintf("%d %s", status, http.StatusText(status))
	return res, nil
}

// take は、前に呼んでから届いた要求の数を返す。
func (g *fakeGitHub) take() int {
	n := len(g.requests)
	g.requests, g.deadlines = nil, nil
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
//
// 期限のある取得は synctest の中で呼び、仮想の時計で待つ。実時間だと、計算機が忙しいだけで期限が来る。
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
	synctest.Test(t, func(t *testing.T) {
		for i, want := range []int{3, 0} {
			env, err := plan("owner").Env(t.Context(), cache)
			if err == nil || !strings.Contains(err.Error(), "https://github.com/apps/koto/installations/new") {
				t.Errorf("%d 回目: Env() error = %v", i+1, err)
			}
			checkMark(t, cache, tokencache.NoApp, g)
			if env["GH_TOKEN"] != BlockedToken || env["GIT_AUTHOR_NAME"] != "koto[bot]" {
				t.Errorf("%d 回目: Env() = %v", i+1, env)
			}
			if got := g.take(); got != want {
				t.Errorf("%d 回目: 問い合わせ = %d 回, want %d 回", i+1, got, want)
			}
		}
	})
}

// checkMark は、owner の覚え書きが kind で、時刻が、取得を始めたときではなく、失敗し終えたときのものであることを見る。
func checkMark(t *testing.T, cache *tokencache.Cache, kind tokencache.MarkKind, g *fakeGitHub) {
	t.Helper()
	if m, ok := cache.GetMark("koto", "github.com", "owner"); !ok || m.Kind != kind || m.At.Before(g.answered) {
		t.Errorf("覚え書き = %+v, %v, want %s で %v 以後", m, ok, kind, g.answered)
	}
}

// 応答が無ければ、残りの問い合わせを続けずに戻り、2 回目からは問い合わせない。App が無いとは見なさない。
func TestEnvRemembersUnreachable(t *testing.T) {
	tests := []struct {
		name string
		g    fakeGitHub
		want int  // 1 回目の要求の数
		hang bool // 期限まで待つ
	}{
		{"つながらない", fakeGitHub{repo: drop}, 1, false},
		{"返事をしない", fakeGitHub{repo: hang}, 1, true},
		{"本文を返さない", fakeGitHub{repo: hangBody}, 1, true},
		{"404・404 の後でつながらない", fakeGitHub{repo: 404, org: 404, user: drop}, 3, false},
		{"404・404 の後で返事をしない", fakeGitHub{repo: 404, org: 404, user: hang}, 3, true},
		{"500 の後でつながらない", fakeGitHub{repo: 500, org: drop}, 2, false},
		{"発行でつながらない", fakeGitHub{repo: 200, issue: drop}, 2, false},
		{"発行で返事をしない", fakeGitHub{repo: 200, issue: hang}, 2, true},
		{"発行で本文を返さない", fakeGitHub{repo: 200, issue: hangBody}, 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache, plan := useFakeGitHub(t, &tt.g)
			synctest.Test(t, func(t *testing.T) {
				for i, want := range []int{tt.want, 0} {
					start := time.Now()
					env, err := plan("owner").Env(t.Context(), cache)
					took := time.Since(start)
					var unreachable *UnreachableError
					if !errors.As(err, &unreachable) || !strings.Contains(err.Error(), "`narikiri run koto -- gh --version` を 1 回実行") {
						t.Errorf("%d 回目: Env() error = %v, want UnreachableError", i+1, err)
					} else if remembered := i == 1; Remembered(err) != remembered || strings.Contains(err.Error(), "秒待った") == remembered {
						t.Errorf("%d 回目: 覚え書きから返した = %v: %v", i+1, Remembered(err), err)
					}
					checkMark(t, cache, tokencache.Unreachable, &tt.g)
					if hung := tt.hang && i == 0; hung && took != 5*time.Second || !hung && took >= time.Second {
						t.Errorf("%d 回目: %v 待った", i+1, took)
					}
					if env["GH_TOKEN"] != BlockedToken {
						t.Errorf("%d 回目: GH_TOKEN = %q", i+1, env["GH_TOKEN"])
					}
					if got := tt.g.take(); got != want {
						t.Errorf("%d 回目: 要求 = %d 回, want %d 回", i+1, got, want)
					}
				}
			})
		})
	}
}

// 応答のある失敗は覚えない。直し方は、ステータスだけでは分からないものに添える。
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
		synctest.Test(t, func(t *testing.T) {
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
		})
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
	// App そのものが無いか、GitHub ではないものが返した 404。owner に App が入っていないとは言えない。
	t.Run("App そのものが無い 404", func(t *testing.T) {
		check(t, &fakeGitHub{repo: 404, org: 404, user: 404, errorBody: `{"message": "Integration not found"}`},
			"調べられない", "app_id の App が GitHub に無い", "narikiri setup")
	})
	t.Run("JSON でない 404", func(t *testing.T) {
		check(t, &fakeGitHub{repo: 404, org: 404, user: 404, errorBody: "<html>blocked</html>"}, "調べられない", "404")
	})
	t.Run("発行の 404", func(t *testing.T) {
		check(t, &fakeGitHub{repo: 200, issue: 404}, "installation access token を取れない")
	})
}

// リポジトリから引けなくても、org に App があればトークンを取れる。取れたものはキャッシュから出す。
func TestEnvIssuesToken(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
		for i, want := range []int{3, 0} {
			env, err := plan("owner").Env(t.Context(), cache)
			if err != nil || env["GH_TOKEN"] != "ghs-new" {
				t.Errorf("%d 回目: GH_TOKEN = %q, %v", i+1, env["GH_TOKEN"], err)
			}
			if got := g.take(); got != want {
				t.Errorf("%d 回目: 要求 = %d 回, want %d 回", i+1, got, want)
			}
		}
	})
}

// 認証が要る操作は、覚え書きを読まずに問い合わせる。取れたトークンは、覚え書きより先に使われる。
func TestNeedsTokenIgnoresMark(t *testing.T) {
	calls := map[string]func(*Plan, context.Context, *tokencache.Cache) error{
		"Token": func(p *Plan, ctx context.Context, cache *tokencache.Cache) error {
			_, err := p.Token(ctx, cache)
			return err
		},
		"Credential": func(p *Plan, ctx context.Context, cache *tokencache.Cache) error {
			_, _, err := p.Credential(ctx, cache)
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
				synctest.Test(t, func(t *testing.T) {
					err := call(plan("owner"), t.Context(), cache)
					if err == nil {
						t.Fatal("前提: 1 回目は失敗する")
					}
					// もう長く待ったので、gh の直接の実行を勧めても通らない。
					if repo == drop && strings.Contains(err.Error(), "narikiri run") {
						t.Errorf("長く待った後のエラー = %v", err)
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
			})
		}
	}
}

// 手元の操作は 5 秒、認証が要る操作は 30 秒まで待つ。期限は、4 往復の合計に 1 回だけ付ける。
// setup の使う AppClient には付けない。
func TestTokenWait(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 404, user: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
		for _, tt := range []struct {
			name string
			want time.Duration
			call func(*Plan) error
		}{
			{"Env", 5 * time.Second, func(p *Plan) error { _, err := p.Env(t.Context(), cache); return err }},
			{"NeedsToken", 30 * time.Second, func(p *Plan) error {
				p.NeedsToken = true
				_, err := p.Env(t.Context(), cache)
				return err
			}},
			{"Token", 30 * time.Second, func(p *Plan) error { _, err := p.Token(t.Context(), cache); return err }},
			{"Credential", 30 * time.Second, func(p *Plan) error { _, _, err := p.Credential(t.Context(), cache); return err }},
		} {
			before := time.Now()
			if err := tt.call(plan(tt.name)); err != nil {
				t.Fatal(err)
			}
			if len(g.deadlines) != 4 {
				t.Errorf("%s: 要求 = %q, want 4 回", tt.name, g.requests)
			}
			for i, d := range g.deadlines {
				if !d.Equal(before.Add(tt.want)) {
					t.Errorf("%s: %d 往復目の期限 = 始めてから %v, want どの往復でも %v", tt.name, i+1, d.Sub(before), tt.want)
				}
			}
			g.take()
		}

		cl, err := AppClient(plan("owner").Forge)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := cl.Apps.Get(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if len(g.deadlines) != 1 || !g.deadlines[0].IsZero() {
			t.Errorf("AppClient の要求の期限 = %v, want 無し", g.deadlines)
		}
	})
}

// 覚え書きは owner ごとで、ほかの owner には効かない。
func TestMarkIsPerOwner(t *testing.T) {
	g := &fakeGitHub{repo: drop, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
		if _, err := plan("alice").Env(t.Context(), cache); err == nil {
			t.Fatal("前提: alice は届かない")
		}
		g.repo = 200
		if env, err := plan("bob").Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-new" {
			t.Errorf("bob の Env() = %q, %v", env["GH_TOKEN"], err)
		}
	})
}

// キャッシュに書けなくても、取れたトークンを使う。
func TestEnvUsesTokenWithoutCache(t *testing.T) {
	g := &fakeGitHub{repo: 200, issue: 201, token: "ghs-new"}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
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
	})
}

// 空のトークンは、用意できなかったものとして扱い、理由を返す。
func TestEmptyTokenIsError(t *testing.T) {
	g := &fakeGitHub{repo: 200, issue: 201}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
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
	})
}

// 要求を組み立てられない owner は、1 度も通信していないので、「届かない」とは言わず、覚えない。
func TestEnvDoesNotRememberUnsentRequest(t *testing.T) {
	g := &fakeGitHub{repo: 404, org: 404, user: 404}
	cache, plan := useFakeGitHub(t, g)
	synctest.Test(t, func(t *testing.T) {
		for _, owner := range []string{"a%zz", ".."} {
			_, err := plan(owner).Env(t.Context(), cache)
			var unreachable *UnreachableError
			if err == nil || errors.As(err, &unreachable) {
				t.Errorf("%q: Env() error = %v, want UnreachableError でないエラー", owner, err)
			}
			if m, ok := cache.GetMark("koto", "github.com", owner); ok || g.take() != 0 {
				t.Errorf("%q: 覚え書き = %+v, 通信せずに終わるはず", owner, m)
			}
		}

		// repo だけが読めない形なら、owner からは引ける。
		g.org, g.issue, g.token = 200, 201, "ghs-new"
		p := plan("owner")
		p.Target.Repo = "a%zz"
		if env, err := p.Env(t.Context(), cache); err != nil || env["GH_TOKEN"] != "ghs-new" {
			t.Errorf("repo だけが読めないときの Env() = %q, %v", env["GH_TOKEN"], err)
		}
	})
}
