package forge

import (
	"fmt"
	"os"
	"strings"
)

// forgejoToken は保存済みの personal access token を読む。
// Forgejo には GitHub App に相当する仕組みが無いので、bot は普通のユーザー
// アカウントであり、認証は失効しない PAT で行う。発行は setup が担当する。
func forgejoToken(p *Plan) (string, error) {
	path := p.Character.Path(p.Forge.TokenFile)
	buf, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("token を読めない（%s）: %w", path, err)
	}
	token := strings.TrimSpace(string(buf))
	if token == "" {
		return "", fmt.Errorf("token が空（%s）", path)
	}
	return token, nil
}
