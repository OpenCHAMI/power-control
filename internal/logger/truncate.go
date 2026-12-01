package logger

import "fmt"

// maxValueLen bounds a logged value. SMD requests can carry every xname in the
// system in their query string, producing ~20k character URLs.
const maxValueLen = 256

// Truncate shortens s to roughly maxValueLen bytes by eliding the middle.
// Keeping the tail preserves what follows an embedded URL, such as the cause of
// a request error.
func Truncate(s string) string {
	if len(s) <= maxValueLen {
		return s
	}
	half := maxValueLen / 2
	return fmt.Sprintf("%s...(%d bytes omitted)...%s", s[:half], len(s)-2*half, s[len(s)-half:])
}
