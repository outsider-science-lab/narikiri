// Package forge は、宛先（ホストと owner）からキャラクターの認証と名義を組み立てる。
package forge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/outsider-science-lab/narikiri/internal/config"
	"github.com/outsider-science-lab/narikiri/internal/remote"
	"github.com/outsider-science-lab/narikiri/internal/tokencache"
)

// BlockedToken は、使えるトークンが無い枠に入れる無効な値。
//
// 枠を空けておくと gh / fgj は自分の設定ファイルにある**人間の**トークンを使い、
// bot のつもりの操作が人間の名義で残る。無効な値を入れておけば、触った時点で認証エラーになる。
// サーバーやコマンドのエラー文にそのまま出ることがあるので、出どころの分かる文字列にしている。
const BlockedToken = "narikiri-blocked"

// blockedSSHCommand は、ssh の代わりに git に呼ばせる、必ず失敗するコマンド。
// git は後ろに ssh の引数を足して sh に渡すので、関数で受けて捨てる。
const blockedSSHCommand = BlockedSSHPrefix + `使える認証が無いので ssh の接続を止めた" >&2; exit 1; }; f`

// blockedSSHNoTarget は、宛先が無いときの blockedSSHCommand。
// --host / --repo は勧めない。渡すと塞ぎが外れ、bot ではなく人間の鍵で通ってしまう。
const blockedSSHNoTarget = BlockedSSHPrefix + `宛先が無いので ssh の接続を止めた（HTTPS の URL を使う。フォージでない宛先なら origin に登録する）" >&2; exit 1; }; f`

// BlockedSSHPrefix は、narikiri が ssh を塞ぐために入れた GIT_SSH_COMMAND の書き出し。
// README の「付け忘れを止める」の設定例も、同じ書き出しにしてある。
const BlockedSSHPrefix = `f() { echo "narikiri: `

// Plan は「この宛先ではこう振る舞う」という決定。ネットワークには触っていない。
// トークンの発行は Env / Token を呼んだときに初めて行う。
type Plan struct {
	Character *config.Character
	Target    remote.Target
	NoTarget  bool          // 宛先そのものが無い（リポジトリの外か、remote が 1 つも無い）。フォージでない origin とは区別する
	Forge     *config.Forge // 宛先がフォージでない、または設定が無ければ nil
	Identity  config.Identity
}

// Kind は宛先の種類。フォージとして扱わない場合は空。
func (p *Plan) Kind() config.Kind {
	if p.Forge == nil {
		return ""
	}
	return p.Forge.Kind
}

// TokenEnv は、この宛先で使えるトークンが入る環境変数名。値は含まない。
// Env は、ここに無い枠も空けずに BlockedToken で埋める。
func (p *Plan) TokenEnv() []string {
	switch p.Kind() {
	case config.KindGitHubApp:
		return []string{"GH_TOKEN", "GH_HOST"}
	case config.KindForgejo:
		return []string{"FGJ_TOKEN", "FGJ_HOST"}
	}
	return nil
}

// Resolve は宛先とキャラクター設定から Plan を組む。
//
// 宛先がフォージとして解決できない（例 backup:/srv/git/outsider-science-lab/narikiri）か、
// そのホストの設定を持っていない場合は、トークンを持たない Plan になる。
// このとき名義だけは fallback_identity から設定するので、
// 呼び出し側はどのリポジトリでも一様にラッパー経由でコマンドを実行できる。
func Resolve(c *config.Character, t remote.Target) *Plan {
	p := &Plan{Character: c, Target: t}
	if t.IsForge() {
		p.Forge = c.Forges[t.Host]
	}
	p.Identity = c.Identity(t.Host)
	return p
}

// Token はこの宛先の認証トークンを返す。宛先がフォージでなければ空を返す。
//
// 宛先がフォージなのにトークンを用意できない場合は、何が足りないのかを名指しするエラーを返す。
func (p *Plan) Token(ctx context.Context, cache *tokencache.Cache) (string, error) {
	switch p.Kind() {
	case config.KindGitHubApp:
		return githubToken(ctx, p, cache)
	case config.KindForgejo:
		return forgejoToken(p)
	}
	if p.Target.IsForge() {
		return "", fmt.Errorf(
			"%s は %s の設定を持っていない（`narikiri setup %s --host %s`）",
			p.Character.Name, p.Target.Host, p.Character.Name, p.Target.Host)
	}
	return "", nil
}

// Credential は、git の credential helper が返す username とトークンを返す。
// remote が HTTPS のときだけ使われる。返せるトークンが無ければエラーにする。
func (p *Plan) Credential(ctx context.Context, cache *tokencache.Cache) (user, token string, err error) {
	token, err = p.Token(ctx, cache)
	if err != nil {
		return "", "", err
	}
	switch p.Kind() {
	case config.KindGitHubApp:
		return "x-access-token", token, nil
	case config.KindForgejo:
		return p.Forge.Login, token, nil
	}
	return "", "", errors.New("フォージ上のリポジトリの URL として読めない")
}

// GitConfig は、GIT_CONFIG_* で git に渡す設定 1 つ。
//
// git の設定は .git/config にもグローバル設定にも書かない。GIT_CONFIG_* で
// このプロセス限定に閉じることで、同じリポジトリを人間や他のエージェントが
// 同時に触っても名義と認証が混ざらない。
type GitConfig struct{ Key, Value string }

// CredentialConfig は、git の HTTPS の認証を helper だけに聞かせる設定を返す。並びの順に意味がある。
//
// GH_TOKEN / FGJ_TOKEN と違い、git の HTTPS の認証は、接続先が決まってから helper が選ぶ。
func CredentialConfig(helper string) []GitConfig {
	return []GitConfig{
		// 空文字で既存の credential.helper 一覧をリセットする（人間の資格情報が使われるのを防ぐ）。
		{"credential.helper", ""},
		{"credential.helper", helper},
		// これを立てないと、git はリポジトリのパスをヘルパーに渡さない。
		// GitHub のトークンは owner ごとに違うので、ホストだけでは選べない。
		{"credential.useHttpPath", "true"},
	}
}

// HTTPSRewrites は、c に設定のある全ホストへの ssh の URL を、git に HTTPS で読ませる設定を返す。
// HTTPS なら CredentialConfig の helper が bot のトークンを渡せる。ssh のままだと、人間の鍵で通る。
//
// insteadOf は前方一致なので、書き方ごとに要る。ふつうの書き方のほかに、urls にある ssh の URL の、
// ポートやユーザー名の付いた書き出しも足す。
//
// 起動時にトークンを取れたかどうかは見ない。取れていなくても、つなぐときに helper が取り直す。
func HTTPSRewrites(c *config.Character, urls []string) []GitConfig {
	var rewrites []GitConfig
	for _, host := range slices.Sorted(maps.Keys(c.Forges)) {
		prefixes := []string{
			"ssh://git@" + host + "/", "ssh://git@" + host + ":22/", "ssh://" + host + "/", "ssh://" + host + ":22/",
			// ":" だけだと、"git@host:/owner/repo" が "https://host//owner/repo" になる。
			"git@" + host + ":", "git@" + host + ":/", host + ":", host + ":/",
		}
		for _, url := range urls {
			h, prefix, ok := remote.SSHPrefix(url)
			if ok && remote.SameHost(h, host) && !slices.Contains(prefixes, prefix) {
				prefixes = append(prefixes, prefix)
			}
		}
		for _, prefix := range prefixes {
			rewrites = append(rewrites, GitConfig{"url.https://" + host + "/.insteadOf", prefix})
		}
	}
	return rewrites
}

// Env はコマンドに注入する環境変数のうち、名義と gh / fgj の認証を組み立てる。必要ならトークンを発行する。
//
// トークンを用意できなくても、返した環境変数は使える。名義を付け、認証を塞いだものになっていて、
// commit や rebase のような手元の操作はそのまま動く。tokenErr はそのときの理由で、
// 認証エラーだけでは何が足りないのか分からないので、呼び出し側が利用者に見せる。
func (p *Plan) Env(ctx context.Context, cache *tokencache.Cache) (env map[string]string, tokenErr error) {
	token, tokenErr := p.Token(ctx, cache)

	env = map[string]string{
		"GIT_AUTHOR_NAME":     p.Identity.Name,
		"GIT_AUTHOR_EMAIL":    p.Identity.Email,
		"GIT_COMMITTER_NAME":  p.Identity.Name,
		"GIT_COMMITTER_EMAIL": p.Identity.Email,

		// 使えるトークンがある枠は、この後で上書きする。
		// GH_ENTERPRISE_TOKEN は、gh が github.com 以外のホストに対して読む。
		"GH_TOKEN":            BlockedToken,
		"GH_ENTERPRISE_TOKEN": BlockedToken,
		"FGJ_TOKEN":           BlockedToken,
	}

	if token == "" {
		token = BlockedToken
	}
	switch p.Kind() {
	case config.KindGitHubApp:
		env["GH_TOKEN"] = token
		// ホストを書かない gh は、GH_HOST か自分の設定ファイルのホストを使う。それが ghe.com の
		// テナントだと、そこへ bot のトークンを送ってしまう。
		env["GH_HOST"] = p.Target.Host
	case config.KindForgejo:
		env["FGJ_TOKEN"] = token
		env["FGJ_HOST"] = p.Target.Host
		// fgj は FGJ_HOST より FGJ_HOSTNAME を優先する。親の環境に別のホストが入っていると、
		// そこへ bot のトークンを送ってしまう。
		env["FGJ_HOSTNAME"] = p.Target.Host
	}

	// 宛先がフォージなのに認証を用意できないときは、ssh も塞ぐ。
	// 空けておくと、人間の SSH 鍵で push が通ってしまう。
	// 宛先が無いときも同じ。HTTPS は credentialHelper が接続先で選ぶが、ssh の鍵は選べない。
	if tokenErr != nil || p.NoTarget {
		env["GIT_SSH_COMMAND"] = blockedSSHCommand
		if p.NoTarget {
			env["GIT_SSH_COMMAND"] = blockedSSHNoTarget
		}
		// 種類を決めておかないと、git が調べるためにコマンドを余分に呼ぶことがある。
		env["GIT_SSH_VARIANT"] = "ssh"
	}

	return env, tokenErr
}
