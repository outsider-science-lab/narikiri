// Package forge は、宛先（ホストと owner）からキャラクターの認証と名義を組み立てる。
package forge

import (
	"context"
	"fmt"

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
const blockedSSHCommand = `f() { echo "narikiri: 使える認証が無いので ssh の接続を止めた" >&2; exit 1; }; f`

// Plan は「この宛先ではこう振る舞う」という決定。ネットワークには触っていない。
// トークンの発行は Env / Token を呼んだときに初めて行う。
type Plan struct {
	Character *config.Character
	Target    remote.Target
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
		return []string{"GH_TOKEN"}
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

// credentialUser は git の credential helper が返す username。
// remote が HTTPS のときだけ使われる。トークンが無い宛先では BlockedToken と組になる。
func (p *Plan) credentialUser() string {
	switch p.Kind() {
	case config.KindGitHubApp:
		return "x-access-token"
	case config.KindForgejo:
		return p.Forge.Login
	}
	return BlockedToken
}

// Env はコマンドに注入する環境変数を組み立てる。必要ならトークンを発行する。
//
// git の設定は .git/config にもグローバル設定にも書かない。GIT_CONFIG_* で
// このプロセス限定に閉じることで、同じリポジトリを人間や他のエージェントが
// 同時に触っても名義と認証が混ざらない。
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
	case config.KindForgejo:
		env["FGJ_TOKEN"] = token
		env["FGJ_HOST"] = p.Target.Host
		// fgj は FGJ_HOST より FGJ_HOSTNAME を優先する。親の環境に別のホストが入っていると、
		// そこへ bot のトークンを送ってしまう。
		env["FGJ_HOSTNAME"] = p.Target.Host
	}

	// 宛先がフォージなのに認証を用意できないときは、ssh も塞ぐ。
	// 空けておくと、人間の SSH 鍵で push が通ってしまう。
	if tokenErr != nil {
		env["GIT_SSH_COMMAND"] = blockedSSHCommand
		// 種類を決めておかないと、git が調べるためにコマンドを余分に呼ぶことがある。
		env["GIT_SSH_VARIANT"] = "ssh"
	}

	// KEY_0 の空文字で既存の credential.helper 一覧をリセットし（人間の資格情報が
	// 使われるのを防ぐ）、KEY_1 でトークンを返すヘルパーを登録する。
	// トークンが無いときも登録するのは、ヘルパーが何も返さないと git が
	// GIT_ASKPASS（エディタが人間の資格情報を返すことがある）に聞きに行くため。
	// $NARIKIRI_TOKEN はシングルクォートのまま渡し、ヘルパー実行時に展開させる。
	env["NARIKIRI_TOKEN"] = token
	env["GIT_CONFIG_COUNT"] = "2"
	env["GIT_CONFIG_KEY_0"] = "credential.helper"
	env["GIT_CONFIG_VALUE_0"] = ""
	env["GIT_CONFIG_KEY_1"] = "credential.helper"
	env["GIT_CONFIG_VALUE_1"] = fmt.Sprintf(
		`!f() { echo username=%s; echo "password=${NARIKIRI_TOKEN}"; }; f`, p.credentialUser())

	return env, tokenErr
}
