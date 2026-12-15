package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const base = `package p

// Doc says what F does.
func F(x int) int {
	y := x + 1 // add one
	/* block
	   comment */
	return y
}
`

func TestCodeChanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		next string
		want bool
	}{
		{"identical", base, false},
		{"doc comment edited", `package p

// Doc now says something else entirely.
func F(x int) int {
	y := x + 1 // add one
	/* block
	   comment */
	return y
}
`, false},
		{"trailing comment edited", `package p

// Doc says what F does.
func F(x int) int {
	y := x + 1 // add two, honest
	/* block
	   comment */
	return y
}
`, false},
		{"block comment deleted", `package p

// Doc says what F does.
func F(x int) int {
	y := x + 1 // add one
	return y
}
`, false},
		{"reformatted only", "package p\n\n// Doc says what F does.\nfunc F(x int) int {\n\t\ty:=x+1 // add one\n\t/* block\n\t   comment */\n\treturn y }\n", false},
		{"one token of code", `package p

// Doc says what F does.
func F(x int) int {
	y := x + 2 // add one
	/* block
	   comment */
	return y
}
`, true},
		{"code under an unchanged comment", `package p

// Doc says what F does.
func F(x int) int {
	y := x + 1 // add one
	/* block
	   comment */
	return y * 2
}
`, true},
		{"go:build constraint added", "//go:build linux\n\n" + base, true},
		{"go:embed directive added", `package p

// Doc says what F does.
//go:noinline
func F(x int) int {
	y := x + 1 // add one
	/* block
	   comment */
	return y
}
`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := codeChanged([]byte(base), []byte(tc.next))
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("codeChanged = %v, want %v", got, tc.want)
			}
		})
	}
}

// `//` inside a string is code, not a comment: a line scanner strips it and
// calls the change comment-only.
func TestCodeChanged_SlashesInStringAreCode(t *testing.T) {
	a := "package p\n\nvar u = \"http://a\"\n"
	b := "package p\n\nvar u = \"http://b\"\n"
	got, err := codeChanged([]byte(a), []byte(b))
	if err != nil || !got {
		t.Fatalf("codeChanged = %v, %v; want true, nil", got, err)
	}
}

func TestCodeChanged_UnparseableIsAnError(t *testing.T) {
	if _, err := codeChanged([]byte(base), []byte("package p\nfunc (")); err == nil {
		t.Fatal("a file that does not parse must be an error, not a verdict")
	}
}

// mutableChange is the part verify.sh and CI call: the git plumbing around
// codeChanged, driven against a scratch repository.
func TestMutableChange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string // path -> content committed after the baseline
		want  bool
	}{
		{"nothing changed", nil, false},
		{"comment-only edit", map[string]string{"a.go": "package p\n\n// changed doc\nfunc F() {}\n"}, false},
		{"one token of code", map[string]string{"a.go": "package p\n\n// doc\nfunc F() { _ = 1 }\n"}, true},
		{"new source file", map[string]string{"b.go": "package p\n"}, true},
		{"test file edit only", map[string]string{"a_test.go": "package p\n\nfunc TestX() {}\n"}, false},
		{"non-Go file edit only", map[string]string{"README.md": "changed\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			run := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@invalid", "-c", "user.name=t"}, args...)...)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			write := func(path, body string) {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			run("init", "-q")
			write("a.go", "package p\n\n// doc\nfunc F() {}\n")
			write("a_test.go", "package p\n")
			write("README.md", "x\n")
			run("add", "-A")
			run("commit", "-qm", "baseline")
			for p, body := range tc.files {
				write(p, body)
			}
			run("add", "-A")
			run("commit", "-qm", "branch work", "--allow-empty")
			t.Chdir(dir)
			got, err := mutableChange("HEAD~1", []string{"."})
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("mutableChange = %v, want %v", got, tc.want)
			}
		})
	}
}

// A Go file outside the directories gremlins is given has nothing to mutate, so
// it must not open the gate: this tool is itself such a file, and the branch
// that adds it failed its own `make verify` before the paths were scoped (#388).
func TestMutableChange_OnlyTheMutatedPaths(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@invalid", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for _, d := range []string{"internal", "scripts"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	write("internal/a.go", "package p\n")
	run("add", "-A")
	run("commit", "-qm", "baseline")
	write("scripts/tool.go", "package main\n")
	run("add", "-A")
	run("commit", "-qm", "tool only")
	t.Chdir(dir)
	if got, err := mutableChange("HEAD~1", []string{"internal"}); err != nil || got {
		t.Fatalf("a new file outside the mutated paths: mutable=%v err=%v, want false", got, err)
	}
	if got, err := mutableChange("HEAD~1", []string{"internal", "scripts"}); err != nil || !got {
		t.Fatalf("the same file inside the mutated paths: mutable=%v err=%v, want true", got, err)
	}
}

// A new Go file that has not been `git add`ed yet is invisible to git diff, yet
// the mutation run mutates it: a local verify before staging must still run the gate.
func TestMutableChange_UntrackedFile(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@invalid", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/a.go")
	run("init", "-q")
	run("add", "-A")
	run("commit", "-qm", "baseline")
	t.Chdir(dir)
	write("internal/b_test.go")
	if got, err := mutableChange("HEAD", []string{"internal"}); err != nil || got {
		t.Fatalf("an untracked test file: mutable=%v err=%v, want false", got, err)
	}
	write("internal/b.go")
	if got, err := mutableChange("HEAD", []string{"internal"}); err != nil || !got {
		t.Fatalf("an untracked source file: mutable=%v err=%v, want true", got, err)
	}
}

// git quotes a path with a space unless asked for -z, and the quoted name then
// names no file: both the untracked scan and the diff scan must survive one.
func TestMutableChange_PathWithASpace(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@invalid", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(dir, "internal", "a b.go")
	if err := os.WriteFile(spaced, []byte("package p\n\nvar X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("init", "-q")
	run("add", "-A")
	run("commit", "-qm", "baseline")
	t.Chdir(dir)
	if err := os.WriteFile(spaced, []byte("package p\n\nvar X = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := mutableChange("HEAD", []string{"internal"}); err != nil || !got {
		t.Fatalf("a code change in a spaced path: mutable=%v err=%v, want true", got, err)
	}
	if err := os.WriteFile(spaced, []byte("package p\n\n// note\nvar X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := mutableChange("HEAD", []string{"internal"}); err != nil || got {
		t.Fatalf("a comment in a spaced path: mutable=%v err=%v, want false", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "c d.go"), []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := mutableChange("HEAD", []string{"internal"}); err != nil || !got {
		t.Fatalf("an untracked spaced file: mutable=%v err=%v, want true", got, err)
	}
}
