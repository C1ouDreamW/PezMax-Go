package kadmin

import "testing"

func TestUsernameContainsChinese(t *testing.T) {
	cases := []struct {
		name     string
		username string
		want     bool
	}{
		{"ascii", "alice_2026", false},
		{"digits only", "123456", false},
		{"latin with underscore", "lab_i9_synth1", false},
		{"simple chinese", "张三", true},
		{"mixed chinese", "alice张三", true},
		{"chinese account id", "用户一号", true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := usernameContainsChinese(test.username); got != test.want {
				t.Fatalf("usernameContainsChinese(%q) = %v, want %v", test.username, got, test.want)
			}
		})
	}
}
