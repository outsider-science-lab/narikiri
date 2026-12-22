package remote

import (
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// SSHEndpoint は、ssh の URL を、git が ssh に渡す形に分けたもの。
type SSHEndpoint struct {
	Dest string // "git@host"。ユーザー名が無ければ "host"
	Port string // 書かれていなければ空
	Path string // 相手のリポジトリのパス。"/~user/repo" は "~user/repo" になる
}

// Host は、接続先のホストを返す。
func (e SSHEndpoint) Host() string {
	return e.Dest[strings.LastIndex(e.Dest, "@")+1:]
}

// ParseSSH は、git が ssh でつなぐ URL を、git（connect.c）と同じ規則で分ける。
// ssh の URL でなければ false を返す。
func ParseSSH(url string) (SSHEndpoint, bool) {
	dest, path, ok := splitSSH(url)
	if !ok {
		return SSHEndpoint{}, false
	}
	if strings.Contains(url, "://") {
		dest, path = decodePercent(dest), decodePercent(path)
	} else {
		path = path[1:] // 区切りの ":"
	}
	if len(path) > 1 && path[1] == '~' {
		path = path[1:]
	}
	dest, port := splitPort(dest)
	return SSHEndpoint{Dest: dest, Port: port, Path: path}, true
}

// SSHPrefix は、ssh の URL のホストと、パスの手前までの書き出しを、書いてあるとおりに返す。
// 例: "ssh://alice@Host:2222/o/r" なら "Host" と "ssh://alice@Host:2222/"。
func SSHPrefix(url string) (host, prefix string, ok bool) {
	e, ok := ParseSSH(url)
	if !ok {
		return "", "", false
	}
	_, path, _ := splitSSH(url)
	n := 1 // 区切りの "/" か ":"
	if strings.HasPrefix(path, ":/") {
		n = 2
	}
	return e.Host(), url[:len(url)-len(path)+n], true
}

// SameHost は、2 つのホスト名が同じものを指すかを返す。大文字小文字と、末尾の "." は区別しない。
func SameHost(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

// splitSSH は、ssh の URL を接続先（[ ] とポートを含む）とパスに分ける。パスの先頭には区切りの文字が付く。
func splitSSH(url string) (dest, path string, ok bool) {
	rest, sep := url, ":"
	if scheme, after, hasScheme := strings.Cut(url, "://"); hasScheme {
		if !slices.Contains([]string{"ssh", "git+ssh", "ssh+git"}, scheme) {
			return "", "", false
		}
		rest, sep = after, "/"
	} else if isLocalPath(url) {
		return "", "", false
	}
	_, end := brackets(rest) // [ ] の中の ":" は区切りではない
	i := strings.Index(rest[end:], sep)
	if i < 0 {
		return "", "", false
	}
	return rest[:end+i], rest[end+i:], true
}

// isLocalPath は、scheme の無い url を、git が手元のパスとして読むかを返す。
func isLocalPath(url string) bool {
	colon, slash := strings.Index(url, ":"), strings.Index(url, "/")
	if colon < 0 || (slash >= 0 && slash < colon) {
		return true
	}
	drive := url[0] | 0x20 // 小文字にする
	return runtime.GOOS == "windows" && colon == 1 && 'a' <= drive && drive <= 'z'
}

// brackets は、"[host]" か "user@[host]" の "[" と "]" の位置を返す。無ければ 0, 0。
func brackets(s string) (start, end int) {
	start = strings.Index(s, "@[") + 1
	if !strings.HasPrefix(s[start:], "[") {
		return 0, 0
	}
	n := strings.Index(s[start:], "]")
	if n < 0 {
		return 0, 0
	}
	return start, start + n
}

// splitPort は、接続先から [ ] を外し、ポートを分ける。"[host:22]" のように、中に書いたポートも読む。
func splitPort(dest string) (host, port string) {
	if start, end := brackets(dest); end > 0 {
		after := dest[end+1:]
		dest = dest[:start] + dest[start+1:end]
		if _, p, _ := strings.Cut(after, ":"); isPort(p) {
			return dest, p
		}
	}
	host, port, _ = strings.Cut(dest, ":")
	if port == "" || isPort(port) {
		return host, port
	}
	return dest, "" // IPv6 のアドレスや、"user:password@host" の ":"
}

func isPort(s string) bool {
	_, err := strconv.ParseUint(s, 10, 16)
	return err == nil
}

// decodePercent は %xx を戻す。git と同じく、%xx として読めないものはそのまま残す。
func decodePercent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil && v != 0 {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Remote は、git remote -v の 1 行。fetch と push で 1 行ずつになる。
type Remote struct {
	Name string
	URL  string // 利用者の insteadOf / pushInsteadOf を当てた、git が実際に使う URL
}

// Remotes は、リポジトリの remote をすべて返す。gitOpts は FromGit と同じ。
// git リポジトリの外など、読めないときは空を返す。
func Remotes(gitOpts ...string) []Remote {
	out, err := exec.Command("git", slices.Concat(gitOpts, []string{"remote", "-v"})...).Output()
	if err != nil {
		return nil
	}
	return parseRemotes(string(out))
}

func parseRemotes(out string) []Remote {
	var remotes []Remote
	for line := range strings.Lines(out) {
		name, rest, _ := strings.Cut(line, "\t")
		// partial clone では " (fetch) [blob:none]" のように続きがあるので、行末とは限らない。
		if i := max(strings.LastIndex(rest, " (fetch)"), strings.LastIndex(rest, " (push)")); i >= 0 {
			remotes = append(remotes, Remote{Name: name, URL: rest[:i]})
		}
	}
	return remotes
}
