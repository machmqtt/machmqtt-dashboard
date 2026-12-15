// Command mutable-go-diff prints "true" when the non-test Go source differs
// from a baseline ref in anything the compiler would see, and "false" when
// every difference is a comment or formatting (#388).
//
// The mutation gate decides from this whether it has anything to mutate.
// `git diff --quiet` cannot: a doc-comment-only branch differs, so the gate ran,
// gremlins found no mutant, and scripts/test-mutation-go.sh rightly refused a
// 0% score, failing `make verify` for a change with nothing to test.
//
// Comparing printed ASTs rather than scanning diff lines is what makes this
// exact: a line scan cannot tell a trailing comment edit from a code edit on the
// same line, nor a `//` inside a string literal from a comment.
//
// Only the given paths are considered, because gremlins mutates only the
// directories test-mutation-go.sh copies out (scripts/mutation-go-paths): a Go
// file elsewhere, such as this tool, can change without giving it anything.
//
// Usage: mutable-go-diff <baseline-ref> <path>...   (run from the repository root)
package main

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: mutable-go-diff <baseline-ref> <path>...")
		os.Exit(2)
	}
	mutable, err := mutableChange(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "mutable-go-diff: %v\n", err)
		os.Exit(2)
	}
	fmt.Println(mutable)
}

func git(args ...string) ([]byte, error) {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func nulFields(out []byte) []string {
	var fields []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			fields = append(fields, f)
		}
	}
	return fields
}

// mutableChange reports whether any non-test .go file differs from baseline in
// code. Added and deleted files always count: gremlins mutates a new file's
// lines, and a deleted one changes what the tests cover.
func mutableChange(baseline string, paths []string) (bool, error) {
	// --no-renames turns a rename into a delete plus an add, so a moved file is
	// never compared against its old self and mistaken for comment-only.
	// -z everywhere: without it git quotes a path containing a space or
	// non-ASCII byte, and the quoted name is then read as a file that does not exist.
	args := append([]string{"diff", "-z", "--name-status", "--no-renames", baseline, "--"}, paths...)
	names, err := git(append(args, ":(exclude)*_test.go")...)
	if err != nil {
		return false, err
	}
	// `git diff` cannot see a file that is not yet tracked, but the mutation run
	// copies the working tree and mutates it all the same.
	untracked, err := git(append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, paths...)...)
	if err != nil {
		return false, err
	}
	for _, path := range nulFields(untracked) {
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			return true, nil
		}
	}
	// name-status -z is status NUL path NUL, repeated.
	fields := nulFields(names)
	if len(fields)%2 != 0 {
		return false, fmt.Errorf("unparseable name-status output: %d fields", len(fields))
	}
	for i := 0; i < len(fields); i += 2 {
		status, path := fields[i], fields[i+1]
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		if status != "M" {
			return true, nil
		}
		old, err := git("show", baseline+":"+path)
		if err != nil {
			return false, err
		}
		cur, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		changed, err := codeChanged(old, cur)
		if err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
		if changed {
			return true, nil
		}
	}
	return false, nil
}

// codeChanged reports whether two versions of one Go file differ in anything
// but comments and layout. Compiler directives live in comments yet change what
// is built (//go:build, //go:embed, //line), so they are kept in the comparison.
func codeChanged(oldSrc, newSrc []byte) (bool, error) {
	a, err := canonical(oldSrc)
	if err != nil {
		return false, fmt.Errorf("baseline version: %w", err)
	}
	b, err := canonical(newSrc)
	if err != nil {
		return false, fmt.Errorf("current version: %w", err)
	}
	return !bytes.Equal(a, b), nil
}

// canonical is the file's token stream, which is blind to comments and layout
// by construction. (Printing a comment-free AST is not: the printer keeps the
// source's line gaps, so deleting a comment line would read as a code change.)
func canonical(src []byte) ([]byte, error) {
	// The scanner accepts any token soup, so a file that does not parse would
	// otherwise get a verdict instead of an error.
	if _, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution); err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var errs []string
	var s scanner.Scanner
	s.Init(file, src, func(pos token.Position, msg string) { errs = append(errs, pos.String()+": "+msg) }, scanner.ScanComments)

	var buf bytes.Buffer
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.COMMENT {
			if isDirective(lit) {
				buf.WriteString(lit + "\n")
			}
			continue
		}
		// An automatic semicolon is the grammar's, not the author's: `return y }`
		// on one line has none where the same code on two lines has one.
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		fmt.Fprintf(&buf, "%s %s\n", tok, lit)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("does not scan: %s", errs[0])
	}
	return buf.Bytes(), nil
}

func isDirective(comment string) bool {
	for _, prefix := range []string{"//go:", "// +build", "//line ", "//export "} {
		if strings.HasPrefix(comment, prefix) {
			return true
		}
	}
	return false
}
