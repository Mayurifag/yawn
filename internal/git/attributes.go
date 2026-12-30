package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

func (c *ExecGitClient) redactByAttributes(categories map[string]fileCategory, paths, revisions []string) error {
	source, set := os.LookupEnv("GIT_ATTR_SOURCE")
	if !set {
		var err error
		source, err = c.runGitCommand("config", "--default=", "--get", "attr.tree")
		if err != nil {
			return fmt.Errorf("cannot read attr.tree: %w", err)
		}
	}
	if source != "" || set {
		tree, err := c.runGitCommand("rev-parse", "--verify", "--end-of-options", source+"^{tree}")
		if err != nil {
			return errors.New("cannot resolve configured Git attribute source")
		}
		revisions = append(revisions, tree)
	}
	if err := c.checkAttributeFiles(paths, revisions); err != nil {
		return fmt.Errorf("cannot validate .gitattributes: %w", err)
	}
	sources := [][]string{nil, {"--cached"}}
	for _, revision := range revisions {
		sources = append(sources, []string{"--source=" + revision})
	}
	input := strings.Join(paths, "\x00") + "\x00"
	for _, options := range sources {
		args := append([]string{"-c", "attr.tree=", "check-attr", "-z", "--stdin"}, options...)
		cmd := c.gitCommand(context.Background(), append(args, "filter", "diff", "yawn")...)
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return strings.HasPrefix(strings.ToUpper(key), "GIT_TRACE") || strings.EqualFold(key, "GIT_ATTR_SOURCE")
		})
		cmd.Stdin = strings.NewReader(input)
		var diagnostics bytes.Buffer
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("cannot check redaction attributes (Git 2.43+ required): %w", err)
		}
		if diagnostics.Len() != 0 {
			return errors.New("git check-attr reported warnings; check .gitattributes before generating a diff")
		}
		applyRedactionAttributes(categories, string(out))
	}
	return nil
}

type attributeText struct{}

func (attributeText) Write(p []byte) (int, error) {
	if bytes.IndexByte(p, 0) >= 0 {
		return 0, errors.New("NUL byte in Git attributes; use a plain text file")
	}
	return len(p), nil
}

func checkWorkingAttributes(name string) error {
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(attributeText{}, f)
	return errors.Join(err, f.Close())
}

func (c *ExecGitClient) checkAttributeFiles(paths, revisions []string) error {
	seen := make(map[string]bool)
	var names []string
	for _, file := range paths {
		for dir := path.Dir(file); !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			name := path.Join(dir, ".gitattributes")
			if err := checkWorkingAttributes(filepath.Join(c.RepoPath, name)); err != nil {
				return err
			}
			names = append(names, name)
		}
	}
	return c.checkStoredAttributes(names, revisions)
}

func (c *ExecGitClient) checkStoredAttributes(names, revisions []string) error {
	const maxPathArgsBytes = 16 * 1024
	queries := [][]string{{"--literal-pathspecs", "ls-files", "--format=%(objectname)", "--"}}
	for _, revision := range revisions {
		queries = append(queries, []string{"--literal-pathspecs", "ls-tree", "--object-only", revision, "--"})
	}
	blobs := make(map[string]bool)
	var input strings.Builder
	for len(names) != 0 {
		n, size := 0, 0
		for n < len(names) && size < maxPathArgsBytes {
			size += len(names[n]) + 3
			n++
		}
		for _, query := range queries {
			out, err := c.runGitCommand(append(query, names[:n]...)...)
			if err != nil {
				return err
			}
			for _, oid := range strings.Fields(out) {
				if !blobs[oid] {
					blobs[oid] = true
					input.WriteString(oid + "\x00")
				}
			}
		}
		names = names[n:]
	}
	if len(blobs) == 0 {
		return nil
	}
	cmd := c.gitCommand(context.Background(), "cat-file", "--batch=%(objecttype) %(objectsize)", "-Z")
	cmd.Stdin = strings.NewReader(input.String())
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = checkAttributeBlobs(bufio.NewReader(out), len(blobs))
	return errors.Join(err, out.Close(), cmd.Wait())
}

func checkAttributeBlobs(r *bufio.Reader, count int) error {
	for range count {
		header, err := r.ReadString(0)
		if err != nil {
			return err
		}
		size, blob := strings.CutPrefix(strings.TrimSuffix(header, "\x00"), "blob ")
		n, err := strconv.ParseInt(size, 10, 64)
		if !blob || err != nil || n < 0 {
			return errors.New("expected a Git attributes blob")
		}
		if _, err := io.CopyN(attributeText{}, r, n); err != nil {
			return err
		}
		if end, err := r.ReadByte(); err != nil || end != 0 {
			return errors.New("incomplete Git attributes blob")
		}
	}
	return nil
}
