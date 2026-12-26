// Package testgit keeps tests away from the git settings of whoever runs them.
package testgit

import (
	"os"
	"testing"
)

// Main runs a package's tests with no user or system git config, such as commit
// signing or hooks, and with an identity to commit as.
func Main(m *testing.M) {
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		os.Setenv(k, v)
	}
	os.Exit(m.Run())
}
