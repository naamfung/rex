package permission

import "rex/internal/shellsafe"

func normalizeShellSafeRedirectsForMatch(subject string) (string, bool) {
	return shellsafe.NormalizeShellSafeRedirectsForMatch(subject)
}
