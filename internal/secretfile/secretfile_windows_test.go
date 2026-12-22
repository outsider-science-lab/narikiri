//go:build windows

package secretfile

import (
	"os"
	"path/filepath"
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
