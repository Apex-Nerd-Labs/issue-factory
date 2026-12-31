package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceGuardsAndScrubbedEnv(t *testing.T) {
	dir := t.TempDir()
	ws := NewFromExistingDir(dir, [][]string{{"env"}, {"echo", "ok"}}, true)

	if err := ws.WriteFile("../escape.txt", "bad"); err == nil {
		t.Fatal("expected traversal write to fail")
	}
	if _, err := ws.ReadFile("../../etc/passwd"); err == nil {
		t.Fatal("expected traversal read to fail")
	}
	if err := ws.WriteFile(".git/config", "evil"); err == nil {
		t.Fatal("expected .git write to fail")
	}

	if err := ws.WriteFile("pkg/hello.txt", "hello world"); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := ws.ReadFile("pkg/hello.txt")
	if err != nil || got != "hello world" {
		t.Fatalf("ReadFile got %q err %v", got, err)
	}

	if _, err := ws.RunCommand(context.Background(), []string{"echo", "ok", "extra"}); err == nil {
		t.Fatal("expected non-exact argv to be blocked")
	}
	if _, err := ws.RunCommand(context.Background(), []string{"sh", "-c", "id"}); err == nil {
		t.Fatal("expected shell command to be blocked")
	}

	t.Setenv("OPENROUTER_API_KEY", "sk-or-secret-value")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "whsec-secret-value")
	res, err := ws.RunCommand(context.Background(), []string{"env"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("RunCommand env failed: err=%v out=%s", err, res.Output)
	}
	if strings.Contains(res.Output, "sk-or-secret-value") || strings.Contains(res.Output, "whsec-secret-value") {
		t.Fatalf("secret leaked into child command env: %s", res.Output)
	}
}

func TestWorkspaceCloneCommitPush(t *testing.T) {
	ctx := context.Background()
	bare := filepath.Join(t.TempDir(), "repo.git")
	seed := filepath.Join(t.TempDir(), "seed")

	mustRun := func(dir string, name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if name == "git" {
			cmd.Env = gitEnv()
		}
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v failed: %s: %v", name, args, string(out), err)
		}
	}
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(seed, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(bare, "git", "init", "--bare", "-b", "main")
	mustRun(seed, "git", "init", "-b", "main")
	mustRun(seed, "git", "config", "user.name", "tester")
	mustRun(seed, "git", "config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(seed, "git", "add", ".")
	mustRun(seed, "git", "commit", "-m", "init")
	mustRun(seed, "git", "remote", "add", "origin", bare)
	mustRun(seed, "git", "push", "-u", "origin", "main")

	ws, err := New(ctx, Options{
		BaseDir:    t.TempDir(),
		JobID:      42,
		CloneURL:   bare,
		BaseBranch: "main",
		Branch:     "fix/42-demo",
	})
	if err != nil {
		t.Fatalf("New workspace: %v", err)
	}
	defer ws.Cleanup()

	if err := ws.WriteFile("fix.txt", "fixed\n"); err != nil {
		t.Fatal(err)
	}
	changed, err := ws.HasChanges(ctx)
	if err != nil || !changed {
		t.Fatalf("expected changes, got changed=%v err=%v", changed, err)
	}
	sha, err := ws.CommitAndPush(ctx, "fix/42-demo", "fix: resolve #42", bare)
	if err != nil || len(sha) < 7 {
		t.Fatalf("CommitAndPush: sha=%q err=%v", sha, err)
	}
}

// gitEnv returns the process environment without the repository variables Git
// sets while a hook runs (GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE, and similar).
// Without this, git commands in these tests operate on the repository being
// committed instead of the temporary repositories created by the test.
func gitEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
			continue
		}
		if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		env = append(env, e)
	}
	return env
}
