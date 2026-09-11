package cmd

import (
	"testing"

	"github.com/outsider-science-lab/narikiri/internal/config"
)

// --host を渡さない setup は fallback_identity だけを直接書く。
// name/email のどちらかが欠けたら、フォージ側の名義を借りず素直にエラーにする。
func TestSetupFallback(t *testing.T) {
	tests := []struct {
		testName string
		name     string
		email    string
		wantErr  bool
	}{
		{"name も email もあれば通す", "koto[bot]", "koto@example.com", false},
		{"name が無ければ止める", "", "koto@example.com", true},
		{"email が無ければ止める", "koto[bot]", "", true},
		{"両方無ければ止める", "", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			c := &config.Character{
				Forges: map[string]*config.Forge{
					"code.ledyba.org": {Kind: config.KindForgejo, Login: "koto"},
				},
			}
			err := setupFallback(c, tt.name, tt.email)
			if (err != nil) != tt.wantErr {
				t.Fatalf("setupFallback() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if c.FallbackIdentity.Name != tt.name || c.FallbackIdentity.Email != tt.email {
				t.Errorf("FallbackIdentity = %+v, want {%s %s}", c.FallbackIdentity, tt.name, tt.email)
			}
			if _, ok := c.Forges["code.ledyba.org"]; !ok {
				t.Error("setupFallback が既存の Forges を消した")
			}
		})
	}
}
