package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// AppsTransport は App 自身（installation ではない）として API を叩く transport を作る。
// setup と installation の解決に使う。
func AppsTransport(f *config.Forge) (*ghinstallation.AppsTransport, error) {
	return ghinstallation.NewAppsTransport(http.DefaultTransport, f.AppID, []byte(f.PrivateKey))
}

// AppClient は App の JWT で認証する GitHub クライアント。
func AppClient(f *config.Forge) (*github.Client, error) {
	atr, err := AppsTransport(f)
	if err != nil {
		return nil, err
	}
	return github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
}

// トークンの取得を待つ長さ。最大 4 往復（インストールの問い合わせ 3 つと発行）の合計。
//
// AppsTransport と AppClient は setup も使うので、期限はそこではなく githubToken で付ける。
const (
	localWait = 5 * time.Second  // 認証が要るとは限らない実行。届かなくても、手元の操作を待たせない
	authWait  = 30 * time.Second // 認証が要る操作
)

// NoAppError は、owner に App がインストールされていないことを表す。
type NoAppError struct {
	Owner, Slug string
	At          time.Time // 覚え書きから返したときは、確かめた時刻。いま確かめたならゼロ値
}

func (e *NoAppError) Error() string {
	return fmt.Sprintf("%s に App がインストールされていない%s。https://github.com/apps/%s/installations/new で入れる。"+
		"入れた後は、次の `gh` と HTTPS の `push` からそのまま使える。ほかのコマンドの中では最長 %d 分かかる",
		e.Owner, checkedAt(e.At), e.Slug, tokencache.NoAppTTL/time.Minute)
}

// UnreachableError は、GitHub から応答が無かったことを表す。
type UnreachableError struct {
	Reason string    // 待った長さと、通信のエラー
	At     time.Time // 覚え書きから返したときは、確かめた時刻。いま確かめたならゼロ値
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("GitHub に届かない%s。%s。ネットワークと HTTPS_PROXY を確かめる。"+
		"届かないと分かってから %d 分は、`gh` と git の HTTPS の認証を除いて、問い合わせずに実行する",
		checkedAt(e.At), e.Reason, tokencache.UnreachableTTL/time.Minute)
}

// checkedAt は、覚え書きを使ったときに、いつ確かめたものかを添える。
func checkedAt(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	age := time.Since(at)
	if age < time.Minute {
		return fmt.Sprintf("（%d 秒前に確かめた）", age/time.Second)
	}
	return fmt.Sprintf("（%d 分前に確かめた）", age/time.Minute)
}

// findInstallation は owner（と分かっていれば repo）からインストールを引く。
//
// インストール ID を設定ファイルに持たないのは、App を新しい org に入れるたびに
// 手で書き足す羽目になり、書き忘れが静かな失敗になるため。owner から引けば
// 設定を触らずに新しい org へ広がる。
func findInstallation(ctx context.Context, cl *github.Client, slug, owner, repo string) (int64, error) {
	finds := []func() (*github.Installation, *github.Response, error){
		func() (*github.Installation, *github.Response, error) {
			return cl.Apps.GetOrganizationInstallation(ctx, owner)
		},
		func() (*github.Installation, *github.Response, error) { return cl.Apps.GetUserInstallation(ctx, owner) },
	}
	if repo != "" {
		finds = slices.Insert(finds, 0, func() (*github.Installation, *github.Response, error) {
			return cl.Apps.GetRepositoryInstallation(ctx, owner, repo)
		})
	}

	var failed error
	for _, find := range finds {
		inst, res, err := find()
		if err == nil {
			return inst.GetID(), nil
		}
		// 届かなければ、残りも届かない。続けると、その分だけ待たせる。
		if res == nil || ctx.Err() != nil {
			return 0, &UnreachableError{Reason: err.Error()}
		}
		if res.StatusCode != http.StatusNotFound {
			failed = fmt.Errorf("%w%s", err, statusHint(res.StatusCode))
		}
	}
	// 1 つでも調べられなかったものがあれば、入っていないとは言い切れない。
	if failed != nil {
		return 0, fmt.Errorf("%s に App がインストールされているか調べられない: %w", owner, failed)
	}
	return 0, &NoAppError{Owner: owner, Slug: slug}
}

// statusHint は、GitHub の応答のステータスだけでは分からない直し方を返す。
func statusHint(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "。app_id と秘密鍵が合っていないか、この PC の時計がずれている。" +
			"時計が合っていれば、`narikiri setup` に --app-id と --private-key を渡し直す"
	case http.StatusForbidden, http.StatusTooManyRequests:
		return "。問い合わせの回数の制限か、App が止められている。" +
			"時間をおいても直らなければ、GitHub で App の状態を確かめる"
	}
	return ""
}

// githubToken は、キャッシュにあるトークンか、新しく発行したものを返す。needsToken の意味は Plan.NeedsToken と同じ。
//
// App が無いことと、応答が無かったことは、短い間覚えておき、呼ぶたびに問い合わせて待たせないようにする。
// ほかの失敗は、長く待たないので覚えない。
func githubToken(ctx context.Context, p *Plan, cache *tokencache.Cache, needsToken bool) (string, error) {
	character, host, owner := p.Character.Name, p.Target.Host, p.Target.Owner
	if owner == "" {
		return "", fmt.Errorf("%s のどの owner のトークンか分からない（--repo <owner>/<repo> を渡す）", host)
	}
	if tok := cache.Get(character, host, owner); tok != "" {
		return tok, nil
	}

	wait := authWait
	if !needsToken {
		wait = localWait
		if m, ok := cache.GetMark(character, host, owner); ok {
			if m.Kind == tokencache.NoApp {
				return "", &NoAppError{Owner: owner, Slug: p.Forge.Slug, At: m.At}
			}
			return "", &UnreachableError{Reason: m.Reason, At: m.At}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	start := time.Now()
	token, expiresAt, err := issueToken(ctx, p)

	// キャッシュは、次に速くするためだけのもの。書けなくても、いまの結果は変えない。
	// Windows では、ほかのプロセスが読んでいる間の置き換えが失敗する。
	var noApp *NoAppError
	var unreachable *UnreachableError
	switch {
	case errors.As(err, &noApp):
		_ = cache.PutMark(character, host, owner, tokencache.Mark{Kind: tokencache.NoApp, At: time.Now()})
	case errors.As(err, &unreachable):
		unreachable.Reason = fmt.Sprintf("%.1f 秒待った: %s", time.Since(start).Seconds(), unreachable.Reason)
		_ = cache.PutMark(character, host, owner, tokencache.Mark{Kind: tokencache.Unreachable, Reason: unreachable.Reason, At: time.Now()})
	case err == nil && token != "":
		_ = cache.Put(character, host, owner, token, expiresAt)
	}
	return token, err
}

// issueToken は、GitHub に問い合わせて installation access token を発行する。
func issueToken(ctx context.Context, p *Plan) (token string, expiresAt time.Time, err error) {
	atr, err := AppsTransport(p.Forge)
	if err != nil {
		return "", time.Time{}, err
	}
	cl, err := github.NewClient(github.WithHTTPClient(&http.Client{Transport: atr}))
	if err != nil {
		return "", time.Time{}, err
	}

	id, err := findInstallation(ctx, cl, p.Forge.Slug, p.Target.Owner, p.Target.Repo)
	if err != nil {
		return "", time.Time{}, err
	}

	itr := ghinstallation.NewFromAppsTransport(atr, id)
	token, err = itr.Token(ctx)
	if err != nil {
		var httpErr *ghinstallation.HTTPError
		isHTTP := errors.As(err, &httpErr)
		// 本文を読む途中で期限が来たものは、HTTPError にならない。
		if ctx.Err() != nil || isHTTP && httpErr.Response == nil {
			return "", time.Time{}, &UnreachableError{Reason: err.Error()}
		}
		hint := ""
		if isHTTP {
			hint = statusHint(httpErr.Response.StatusCode)
		}
		return "", time.Time{}, fmt.Errorf("installation access token を取れない: %w%s", err, hint)
	}
	expiresAt, _, err = itr.Expiry()
	return token, expiresAt, err
}
