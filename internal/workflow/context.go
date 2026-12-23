package workflow

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ContextLimit caps the context files of one workflow together, as every agent
// step is sent all of them.
const ContextLimit = 256 << 10

// IsFactoryPath reports whether p names a factory or reference context file
// (a full path or one starting with ~/).
func IsFactoryPath(p string) bool {
	return strings.HasPrefix(p, "~/") || filepath.IsAbs(p)
}

// ValidateWorkingPath checks that a workspace-relative context path is
// non-empty, stays inside the workspace root, and does not point inside .git/.
func ValidateWorkingPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("must not be empty")
	}
	if !filepath.IsLocal(p) {
		return fmt.Errorf("must be a path inside the workspace")
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if first, _, _ := strings.Cut(clean, "/"); strings.EqualFold(first, ".git") {
		return fmt.Errorf("must not be inside .git/")
	}
	return nil
}

// ContextFile is one of a workflow's context files, as it was when read.
type ContextFile struct {
	Path string `json:"path"` // as the workflow names it
	Text string `json:"text"`
}

var reviewBy = regexp.MustCompile(`(?m)^review_by:[ \t]*(\d{4}-\d{2}-\d{2})[ \t\r]*$`)

// Overdue returns the review_by date in the file's front matter if that date
// has passed, and otherwise "".
func (f ContextFile) Overdue(now time.Time) string {
	rest, ok := strings.CutPrefix(f.Text, "---\n")
	if !ok {
		return ""
	}
	head, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return ""
	}
	m := reviewBy.FindStringSubmatch(head)
	if m == nil || now.Format(time.DateOnly) <= m[1] {
		return ""
	}
	return m[1]
}

// LoadContext reads the files a workflow lists under context. A file that
// cannot be read is an error, so that no run starts without what it asked for.
func LoadContext(paths []string) ([]ContextFile, error) {
	var files []ContextFile
	left := int64(ContextLimit)
	for _, p := range paths {
		b, err := readContext(p, left)
		if err != nil {
			return nil, fmt.Errorf("Context file %s: %w", p, err)
		}
		left -= int64(len(b))
		files = append(files, ContextFile{Path: p, Text: string(b)})
	}
	return files, nil
}

func readContext(p string, limit int64) ([]byte, error) {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		p = filepath.Join(home, rest)
	}
	// Checked before opening, as opening a pipe would hang.
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("it is not a file")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, err
	case int64(len(b)) > limit:
		return nil, fmt.Errorf("the context files come to more than %d KiB", ContextLimit>>10)
	case !utf8.Valid(b):
		return nil, fmt.Errorf("it is not text")
	}
	return b, nil
}
