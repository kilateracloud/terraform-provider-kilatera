// Package utils has pure functions.
package utils

import "strings"

// Quote makes one word of a shell command from any text.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
