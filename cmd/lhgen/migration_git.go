package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

// git runs git in dir and returns its standard output.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

// gitRun runs git in dir for its exit status only.
func gitRun(dir string, args ...string) error {
	_, err := git(dir, args...)
	return err
}

// targetLedger reads the ledger folder dir as the revision ref has it: the text of its
// versions.txt ("" when ref has none) and the names of its *.sql files (none when ref lacks the
// folder, as for a ledger this branch creates).
func targetLedger(dir, ref string) (text string, files []string, err error) {
	if gitRun(dir, "cat-file", "-e", ref+":./"+ledgerFile) == nil {
		if text, err = git(dir, "show", ref+":./"+ledgerFile); err != nil {
			return "", nil, err
		}
	}
	// ls-tree in a subfolder lists that folder of ref, its names relative to it; nothing when ref
	// lacks the folder.
	out, err := git(dir, "ls-tree", "--name-only", ref)
	if err != nil {
		return "", nil, err
	}
	for name := range strings.Lines(out) {
		name = strings.TrimSpace(name)
		if ok, _ := path.Match("*.sql", name); ok && !strings.Contains(name, "/") {
			files = append(files, name)
		}
	}
	return text, files, nil
}
