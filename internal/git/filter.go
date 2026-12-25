package git

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Mayurifag/yawn/internal/config"
)

type fileCategory int

const (
	catNormal fileCategory = iota
	catBinary
	catLockfile
	catGitCrypt
	catEncrypted
	catSkipped
	catLarge
)

func (c fileCategory) label() string {
	switch c {
	case catBinary:
		return "binary"
	case catLockfile:
		return "lockfile"
	case catGitCrypt:
		return "git-crypt"
	case catEncrypted:
		return "encrypted"
	case catSkipped:
		return "skipped"
	case catLarge:
		return "large diff omitted"
	}
	return "normal"
}

type numstatEntry struct {
	additions string
	deletions string
	binary    bool
	path      string
}

type classifiedFile struct {
	entry    numstatEntry
	category fileCategory
}

var lockfileBasenames = map[string]struct{}{
	"go.sum":            {},
	"package-lock.json": {},
	"yarn.lock":         {},
	"pnpm-lock.yaml":    {},
	"Cargo.lock":        {},
	"Gemfile.lock":      {},
	"uv.lock":           {},
	"composer.lock":     {},
	"Pipfile.lock":      {},
	"poetry.lock":       {},
	"mix.lock":          {},
	"bun.lock":          {},
	"bun.lockb":         {},
	"Podfile.lock":      {},
}

var encryptedSuffixes = []string{".ejson", ".age", ".gpg", ".enc"}

func parseNumstatEntries(output string) []numstatEntry {
	entries := make([]numstatEntry, 0, strings.Count(output, "\x00"))
	for record := range strings.SplitSeq(output, "\x00") {
		additions, rest, _ := strings.Cut(record, "\t")
		deletions, name, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		entries = append(entries, numstatEntry{
			additions: additions,
			deletions: deletions,
			binary:    additions == "-" && deletions == "-",
			path:      name,
		})
	}
	return entries
}

func (c *ExecGitClient) skipConfigFiles(categories map[string]fileCategory, paths []string) error {
	for _, file := range c.ConfigFiles {
		if file == "" {
			continue
		}
		absolute, err := filepath.Abs(file)
		if err != nil {
			return err
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if os.IsNotExist(err) {
			dir, dirErr := filepath.EvalSymlinks(filepath.Dir(absolute))
			if os.IsNotExist(dirErr) {
				continue
			}
			resolved, err = filepath.Join(dir, filepath.Base(absolute)), dirErr
		}
		if err != nil {
			return fmt.Errorf("resolving config path: %w", err)
		}
		for _, name := range paths {
			if strings.EqualFold(filepath.Join(c.RepoPath, name), resolved) {
				categories[name] = catSkipped
			}
		}
	}
	return nil
}

func classifyEntry(repo string, e numstatEntry) fileCategory {
	base := path.Base(e.path)
	if strings.EqualFold(base, config.ProjectConfigName) ||
		(strings.EqualFold(base, config.UserConfigFileName) && strings.EqualFold(filepath.Base(filepath.Join(repo, path.Dir(e.path))), config.UserConfigDirName)) {
		return catSkipped
	}
	if _, ok := lockfileBasenames[base]; ok {
		return catLockfile
	}
	for _, suffix := range encryptedSuffixes {
		if strings.HasSuffix(base, suffix) {
			return catEncrypted
		}
	}
	if e.binary {
		return catBinary
	}
	return catNormal
}

func formatRedactedSummary(redacted []classifiedFile) string {
	if len(redacted) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("### Files redacted from diff (summary only):\n")
	for i, r := range redacted {
		var stat string
		if r.entry.binary {
			stat = "binary"
		} else {
			stat = fmt.Sprintf("+%s -%s", r.entry.additions, r.entry.deletions)
		}
		line := fmt.Sprintf("- %s: %s, %s\n", r.entry.path, r.category.label(), stat)
		if b.Len()+len(line) > MaxDiffBytes-80 {
			fmt.Fprintf(&b, "... %d more file(s) omitted.\n", len(redacted)-i)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

func applyRedactionAttributes(categories map[string]fileCategory, output string) {
	for output != "" {
		name, rest, _ := strings.Cut(output, "\x00")
		attr, rest, _ := strings.Cut(rest, "\x00")
		value, rest, _ := strings.Cut(rest, "\x00")
		output = rest
		switch attr {
		case "yawn":
			if value == "skip" || value == "set" || value == "true" {
				categories[name] = catSkipped
			}
		case "filter", "diff":
			if categories[name] != catSkipped && (value == "git-crypt" || strings.HasPrefix(value, "git-crypt-")) {
				categories[name] = catGitCrypt
			}
		}
	}
}
