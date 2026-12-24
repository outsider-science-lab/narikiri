//go:build windows

package secretfile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// unmappedSID は、どのアカウントにも対応しない SID。削除されたユーザーや、
// サンドボックスが作った一時的な principal の ACE がこの形で残る。
const unmappedSID = "S-1-5-21-1-2-3-4"

// 許可対象外の trustee が複数あり、アカウントに対応しない SID が混じっていても、
// 案内どおりのコマンドで直る。icacls はそういう SID を /remove や /grant に渡すと
// 1332（ERROR_NONE_MAPPED）で全体を失敗させるので、テストの ACE も icacls ではなく
// API で付ける。親ディレクトリの継承は切り、%TEMP% の ACL に結果が左右されないようにする。
func TestCheckFixCommandWithMultipleTrustees(t *testing.T) {
	// ディレクトリから継承させる ACE と、ファイルに明示的に付ける ACE。
	// BU は Users、WD は Everyone。
	const (
		inheritedACEs = "(A;OICI;FR;;;" + unmappedSID + ")(A;OICI;FR;;;BU)"
		explicitACEs  = "(A;;FR;;;WD)(A;;FR;;;" + unmappedSID + ")"
	)
	tests := []struct {
		name      string
		dirACEs   string
		fileACEs  string
		wantInErr []string
	}{
		{"継承のみ", inheritedACEs, "", []string{unmappedSID, "S-1-5-32-545", "親ディレクトリから継承"}},
		{"明示のみ", "", explicitACEs, []string{unmappedSID, "S-1-1-0"}},
		{"継承と明示", inheritedACEs, explicitACEs, []string{unmappedSID, "S-1-5-32-545", "S-1-1-0", "親ディレクトリから継承"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			self, err := currentUserSID()
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "loose")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			setDACL(t, dir, dirSDDL(self.String())+tt.dirACEs, windows.PROTECTED_DACL_SECURITY_INFORMATION)

			path := filepath.Join(dir, "secret.txt")
			if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.fileACEs != "" {
				setDACL(t, path, "D:"+tt.fileACEs, windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
			}

			err = Check(path)
			if err == nil {
				t.Fatal("緩いファイルの Check が通ってしまった")
			}
			for _, want := range tt.wantInErr {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("前提の ACE が検出されていない（%q が無い）: %v", want, err)
				}
			}

			runFixCommands(t, err, path)
			if err := Check(path); err != nil {
				t.Errorf("案内どおり直したはずなのに Check がまだ失敗する: %v", err)
			}
			if _, err := os.ReadFile(path); err != nil {
				t.Errorf("案内どおり直したら自分で読めなくなった: %v", err)
			}
		})
	}
}

// ディレクトリ自身に明示的に付いた ACE があっても、案内どおりのコマンドをすべて
// 実行すれば、その後に中へ作ったファイルの Check が通る。親からの継承・明示・
// アカウントに対応しない SID が重なった状態で見る。
func TestCheckFixCommandAlsoFixesDirectory(t *testing.T) {
	self, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	setDACL(t, parent, dirSDDL(self.String())+"(A;OICI;FR;;;BU)", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	dir := filepath.Join(parent, "loose")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	setDACL(t, dir, "D:(A;OICI;FR;;;WD)(A;OICI;FR;;;"+unmappedSID+")", windows.UNPROTECTED_DACL_SECURITY_INFORMATION)

	// Write は保護された DACL を渡して作るので、継承を見るには os.WriteFile を使う。
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = Check(path)
	if err == nil {
		t.Fatal("緩いファイルの Check が通ってしまった")
	}
	for _, want := range []string{"S-1-1-0", unmappedSID, "S-1-5-32-545"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("前提の ACE が検出されていない（%q が無い）: %v", want, err)
		}
	}

	runFixCommands(t, err, path)
	runFixCommands(t, err, dir)
	if err := Check(path); err != nil {
		t.Errorf("案内どおり直したはずなのに Check がまだ失敗する: %v", err)
	}
	created := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(created, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Check(created); err != nil {
		t.Errorf("案内どおり直したディレクトリに作ったファイルの Check が失敗した: %v", err)
	}
}

// 同じ trustee に明示的な ACE と継承された ACE の両方があっても、ディレクトリを直す
// 案内が出る。DACL では明示的な ACE が先に並ぶ。ほかの trustee の継承 ACE があると
// それだけで案内が出るので、許可対象外の trustee は 1 つだけにする。
func TestCheckMentionsDirectoryWhenExplicitAndInherited(t *testing.T) {
	self, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	setDACL(t, dir, dirSDDL(self.String())+"(A;OICI;FR;;;WD)", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	setDACL(t, path, "D:(A;;FR;;;WD)", windows.UNPROTECTED_DACL_SECURITY_INFORMATION)

	err = Check(path)
	if err == nil {
		t.Fatal("緩いファイルの Check が通ってしまった")
	}
	if !strings.Contains(err.Error(), `icacls "`+dir+`"`) {
		t.Errorf("ディレクトリを直す icacls コマンドが見当たらない: %v", err)
	}
	if n := strings.Count(err.Error(), "S-1-1-0"); n != 1 {
		t.Errorf("同じ trustee が %d 回載っている（1 回のはず）: %v", n, err)
	}
}

// 通常の許可 ACE 以外の型も、許可し得るものは見逃さない。条件付きの許可（XA）は通常の
// 許可と同じに扱い、object 系の許可（OA）は相手によらず止める。拒否（D・XD）は通す。
func TestCheckAceTypes(t *testing.T) {
	self, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	const (
		cond = "(Member_of {SID(WD)})"
		guid = "bf967aba-0de6-11d0-a285-00aa003049e2"
	)
	xaEveryone := "(XA;;FR;;;WD;" + cond + ")"
	xaSelf := "(XA;;FR;;;" + self.String() + ";" + cond + ")"
	oaEveryone := "(OA;;FR;" + guid + ";;WD)"
	oaSelf := "(OA;;FR;" + guid + ";;" + self.String() + ")"
	const (
		touchable    = "所有者以外から触れる（"
		undetermined = "所有者以外から触れないと確かめられない（"
	)
	tests := []struct {
		name      string
		aces      string
		inherited bool // ACE を親ディレクトリに付けて、ファイルに継承させる
		wantTypes []uint8
		wantInErr []string // 空なら Check が通る
	}{
		{"条件付き許可・許可対象外", xaEveryone, false, []uint8{accessAllowedCallbackACEType}, []string{touchable, "S-1-1-0)（条件付き）"}},
		{"条件付き許可・自分", xaSelf, false, []uint8{accessAllowedCallbackACEType}, nil},
		{"条件付き許可・継承", strings.Replace(xaEveryone, "XA;;", "XA;OICI;", 1), true, []uint8{accessAllowedCallbackACEType}, []string{touchable, "S-1-1-0", "親ディレクトリから継承"}},
		{"object 系の許可・許可対象外", oaEveryone, false, []uint8{accessAllowedObjectACEType}, []string{undetermined, "0x05"}},
		{"object 系の許可・自分", oaSelf, false, []uint8{accessAllowedObjectACEType}, []string{undetermined, "0x05"}},
		{"object 系の許可・継承", strings.Replace(oaEveryone, "OA;;", "OA;OICI;", 1), true, []uint8{accessAllowedObjectACEType}, []string{undetermined, "0x05", "親ディレクトリから継承"}},
		{"条件付き許可と object 系の許可", xaEveryone + oaEveryone, false, []uint8{accessAllowedCallbackACEType, accessAllowedObjectACEType}, []string{touchable, "S-1-1-0", "0x05"}},
		{"拒否", "(D;;FW;;;" + unmappedSID + ")(XD;;FW;;;" + unmappedSID + ";" + cond + ")(OD;;FW;" + guid + ";;" + unmappedSID + ")", false, []uint8{windows.ACCESS_DENIED_ACE_TYPE, accessDeniedCallbackACEType, accessDeniedObjectACEType}, nil},
		{"通常の許可と条件付き許可", "(A;;FR;;;WD)" + xaEveryone, false, []uint8{windows.ACCESS_ALLOWED_ACE_TYPE, accessAllowedCallbackACEType}, []string{touchable, "S-1-1-0), ", "S-1-1-0)（条件付き）"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dirACEs, fileACEs := "", tt.aces
			if tt.inherited {
				dirACEs, fileACEs = tt.aces, ""
			}
			dir := filepath.Join(t.TempDir(), "loose")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			setDACL(t, dir, dirSDDL(self.String())+dirACEs, windows.PROTECTED_DACL_SECURITY_INFORMATION)
			path := filepath.Join(dir, "secret.txt")
			if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
				t.Fatal(err)
			}
			if fileACEs != "" {
				setDACL(t, path, "D:"+fileACEs, windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
			}
			// 書いたとおりの型で載っていなければ、別のものを試していることになる。
			types := aceTypes(t, path)
			for _, want := range tt.wantTypes {
				if !slices.Contains(types, want) {
					t.Fatalf("前提の型 0x%02x の ACE が載っていない: %v", want, types)
				}
			}

			err := Check(path)
			if len(tt.wantInErr) == 0 {
				if err != nil {
					t.Errorf("Check が失敗した: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("緩いファイルの Check が通ってしまった")
			}
			for _, want := range tt.wantInErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("エラーに %q が無い: %v", want, err)
				}
			}

			runFixCommands(t, err, path)
			if err := Check(path); err != nil {
				t.Errorf("案内どおり直したはずなのに Check がまだ失敗する: %v", err)
			}
			if _, err := os.ReadFile(path); err != nil {
				t.Errorf("案内どおり直したら自分で読めなくなった: %v", err)
			}
		})
	}
}

// aceTypes は path の DACL に載っている ACE の型を、並び順に返す。
func aceTypes(t *testing.T, path string) []uint8 {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var types []uint8
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		types = append(types, ace.Header.AceType)
	}
	return types
}

// setDACL は path の DACL を sddl のものに置き換える。protection には継承を切るか
// 受け取るかを表す PROTECTED_ / UNPROTECTED_DACL_SECURITY_INFORMATION を渡す。
func setDACL(t *testing.T, path, sddl string, protection windows.SECURITY_INFORMATION) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|protection, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}
