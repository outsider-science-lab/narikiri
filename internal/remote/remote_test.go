package remote

import (
	"os/exec"
	"testing"
)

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

func TestFromGitWithoutOrigin(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	// origin が無いのは「フォージ無し」と同じ扱い。名義だけ付けて実行できるようにする。
	got, url, err := FromGit(dir)
	if err != nil {
		t.Fatalf("origin が無いリポジトリでエラーにしてはいけない: %v", err)
	}
	if got != (Target{}) || url != "" {
		t.Errorf("FromGit = %+v, %q, want 空", got, url)
	}
}

func TestFromGitOutsideRepository(t *testing.T) {
	// git リポジトリの外では、宛先を決めようがないのでエラーにする。
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", dir)
	if _, _, err := FromGit(dir); err == nil {
		t.Error("git リポジトリの外ではエラーにするべき")
	}
}
