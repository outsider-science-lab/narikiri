package remote

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		url  string
		want Target
	}{
		// このレポジトリ群で実際に使われている形
		{"git@github.com:outsider-science-lab/narikiri.git", Target{"github.com", "outsider-science-lab", "narikiri"}},
		{"ssh://git@code.ledyba.org:2222/outsider-science-lab/narikiri.git", Target{"code.ledyba.org", "outsider-science-lab", "narikiri"}},

		{"https://github.com/owner/repo", Target{"github.com", "owner", "repo"}},
		{"https://github.com/owner/repo.git", Target{"github.com", "owner", "repo"}},
		{"https://user:pass@code.ledyba.org/owner/repo.git", Target{"code.ledyba.org", "owner", "repo"}},
		{"ssh://git@github.com/owner/repo.git", Target{"github.com", "owner", "repo"}},
		{"git@github.com:owner/repo", Target{"github.com", "owner", "repo"}},

		// フォージ無し。推測せずに空を返す
		{"backup:/srv/git/outsider-science-lab/narikiri", Target{}},
		{"/srv/git/outsider-science-lab/narikiri", Target{}},
		{"../sibling", Target{}},
		{"git@github.com:owner", Target{}},                     // repo が無い
		{"https://code.ledyba.org/owner/group/repo", Target{}}, // 2階層でない
		{"", Target{}},
	}

	for _, tt := range tests {
		got := Parse(tt.url)
		if got != tt.want {
			t.Errorf("Parse(%q) = %+v, want %+v", tt.url, got, tt.want)
		}
	}
}

func TestIsForge(t *testing.T) {
	if !Parse("git@github.com:owner/repo.git").IsForge() {
		t.Error("github の SSH URL はフォージとして解決されるべき")
	}
	if Parse("backup:/srv/git/outsider-science-lab/narikiri").IsForge() {
		t.Error("backup: の絶対パスはフォージ扱いしてはいけない")
	}
}
