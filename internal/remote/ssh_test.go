package remote

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// diagURL は、git 自身が url をどう分けるかを返す。ssh でなければ false。
func diagURL(t *testing.T, dir, url string) (SSHEndpoint, bool) {
	t.Helper()
	out, _ := exec.Command("git", "-C", dir, "fetch-pack", "--diag-url", url).Output()
	got := map[string]string{}
	for line := range strings.Lines(string(out)) {
		k, v, _ := strings.Cut(strings.TrimPrefix(strings.TrimRight(line, "\r\n"), "Diag: "), "=")
		got[k] = v
	}
	if got["protocol"] != "ssh" {
		return SSHEndpoint{}, false
	}
	port := got["port"]
	if port == "NONE" {
		port = ""
	}
	return SSHEndpoint{Dest: got["userandhost"], Port: port, Path: got["path"]}, true
}

// 関門は、この結果と、git が ssh に渡す引数を比べる。git の分け方と同じでなければならない。
func TestParseSSHMatchesGit(t *testing.T) {
	isolateGit(t)
	dir := gitInit(t)
	n := 0
	for _, url := range []string{
		"ssh://git@host/o/r.git", "ssh://git@host:2222/o/r", "ssh://host/o/r", "git+ssh://host/o/r", "ssh+git://host/o/r",
		"ssh://Host.:2222/o/r", "ssh://host:/o/r", "ssh://host/~user/r", "ssh://host/%7Euser/r", "ssh://host//o", "ssh://host/",
		"ssh://a%40b@host/a%20b%zz%", "ssh://user:pass@host/o", "ssh://a@b@host/o", "ssh://host/a?b#c",
		"ssh://[::1]/o/r", "ssh://git@[::1]:22/o/r", "ssh://[git@host:22]/o", "ssh://[git@host]:22/o",
		"ssh://host:x/o", "ssh://host:99999/o",

		"git@host:o/r.git", "git@host:/srv/o/r", "host:o/r", "host:/srv/o r", "host:/~user/r", "host:~user/r", "host:a:b", "git@host:",
		"[git@host:2222]:o/r", "git@[host:22]:o", "[host]:o", "[host]:22:o", "[::1]:o/r", "git@[::1]:/o/r", "[host:x]:o", "ssh:/o/r",

		// ssh ではないもの
		"https://host/o/r", "SSH://host/o/r", "file:///srv/o", "/srv/o", "../o", "./a:b", "a/b:c", "//host/a:b", "ssh://host", "o",
		"C:/srv/o", "c:o", // Windows ではドライブ、ほかでは 1 文字のホスト
	} {
		want, wantOK := diagURL(t, dir, url)
		got, ok := ParseSSH(url)
		if got != want || ok != wantOK {
			t.Errorf("ParseSSH(%q) = %+v, %t, git は %+v, %t", url, got, ok, want, wantOK)
		}
		if wantOK {
			n++
		}
	}
	if n < 30 {
		t.Errorf("git が ssh と答えたのは %d 個。答え合わせになっていない", n)
	}
}

func TestSSHPrefix(t *testing.T) {
	tests := []struct{ url, host, prefix string }{
		{"ssh://alice@Host:2222/o/r", "Host", "ssh://alice@Host:2222/"},
		{"git+ssh://host/o/r", "host", "git+ssh://host/"},
		{"git@host:o/r", "host", "git@host:"},
		{"git@host:/o/r", "host", "git@host:/"},
		{"[git@host:2222]:o/r", "host", "[git@host:2222]:"},
		{"https://host/o/r", "", ""},
		{"/srv/o", "", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		host, prefix, ok := SSHPrefix(tt.url)
		if host != tt.host || prefix != tt.prefix || ok != (tt.prefix != "") {
			t.Errorf("SSHPrefix(%q) = %q, %q, %t", tt.url, host, prefix, ok)
		}
	}
}

func TestSameHost(t *testing.T) {
	if !SameHost("Code.Ledyba.Org.", "code.ledyba.org") || SameHost("code.ledyba.org", "ledyba.org") {
		t.Error("大文字小文字と末尾の . だけを無視する")
	}
}

func TestParseRemotes(t *testing.T) {
	got := parseRemotes("origin\tbackup:/srv/a (push) b (fetch) [blob:none]\n" +
		"origin\tbackup:/srv/a (push)\norigin\tbackup:/srv/b (push)\nx\thttps://host/o/r (fetch)\n")
	want := []Remote{
		{"origin", "backup:/srv/a (push) b"}, {"origin", "backup:/srv/a"}, {"origin", "backup:/srv/b"}, {"x", "https://host/o/r"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("parseRemotes() = %q, want %q", got, want)
	}
}
