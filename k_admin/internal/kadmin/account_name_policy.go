package kadmin

import "unicode"

// usernameContainsChinese reports whether the account name contains any Han
// character. New registrations and renames must reject such names; existing
// accounts are deliberately left untouched by this policy.
func usernameContainsChinese(username string) bool {
	for _, r := range username {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
