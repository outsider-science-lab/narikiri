package forge

import (
	"fmt"
)

// forgejoToken は保存済みの personal access token を返す。
// Forgejo には GitHub App に相当する仕組みが無いので、bot は普通のユーザー
// アカウントであり、認証は失効しない PAT で行う。発行は setup が担当する。
func forgejoToken(p *Plan) (string, error) {
	if p.Forge.Token == "" {
		return "", fmt.Errorf("%s の token が設定に無い（`narikiri setup %s --host %s`）",
			p.Target.Host, p.Character.Name, p.Target.Host)
	}
	return p.Forge.Token, nil
}
