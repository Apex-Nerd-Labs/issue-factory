package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// CommandResult captures the outcome of an allowlisted command run.
type CommandResult struct {
	Argv     []string
	ExitCode int
	Output   string
	Duration time.Duration
}

// Workspace provides sandboxed file, search, command, and git operations for one job.
type Workspace interface {
	Dir() string
	ReadFile(relPath string) (string, error)
	WriteFile(relPath, content string) error
	ListFiles(relDir string) ([]string, error)
	SearchFiles(pattern string) ([]string, error)
	RunCommand(ctx context.Context, argv []string) (CommandResult, error)
	GitDiff(ctx context.Context) (string, error)
	HasChanges(ctx context.Context) (bool, error)
	CommitAndPush(ctx context.Context, branch, message, pushURL string) (string, error)
	Cleanup() error
}

// Options configures a LocalWorkspace or ContainerWorkspace.
type Options struct {
	BaseDir          string
	JobID            int64
	CloneURL         string
	BaseBranch       string
	Branch           string
	CheckoutExisting bool
	AllowedCommands  [][]string
	OfflineGoFlags   bool
	GoModCache       string
	ContainerMode    bool
	ContainerImage   string
}

type LocalWorkspace struct {
	dir             string
	allowedCommands [][]string
	offlineGoFlags  bool
	goModCache      string
}

// New creates a workspace, clones the repo, and checks out the target branch.
func New(ctx context.Context, opts Options) (Workspace, error) {
	if opts.BaseDir == "" {
		opts.BaseDir = "./workdirs"
	}
	if err := os.MkdirAll(opts.BaseDir, 0o750); err != nil {
		return nil, fmt.Errorf("create workspace base dir: %w", err)
	}
	dir, err := os.MkdirTemp(opts.BaseDir, fmt.Sprintf("job-%d-*", opts.JobID))
	if err != nil {
		return nil, fmt.Errorf("create job dir: %w", err)
	}
	lw := &LocalWorkspace{
		dir:             dir,
		allowedCommands: opts.AllowedCommands,
		offlineGoFlags:  opts.OfflineGoFlags,
		goModCache:      opts.GoModCache,
	}
	if opts.CloneURL != "" {
		if err := lw.cloneAndCheckout(ctx, opts.CloneURL, opts.BaseBranch, opts.Branch, opts.CheckoutExisting); err != nil {
			_ = lw.Cleanup()
			return nil, err
		}
	}
	if opts.ContainerMode {
		return &ContainerWorkspace{
			LocalWorkspace: lw,
			image:          opts.ContainerImage,
		}, nil
	}
	return lw, nil
}

// NewFromExistingDir wraps an existing local directory (useful in tests).
func NewFromExistingDir(dir string, allowed [][]string, offlineGo bool) *LocalWorkspace {
	return &LocalWorkspace{
		dir:             dir,
		allowedCommands: allowed,
		offlineGoFlags:  offlineGo,
	}
}

func (w *LocalWorkspace) Dir() string { return w.dir }

func (w *LocalWorkspace) Cleanup() error {
	if w.dir == "" {
		return nil
	}
	return os.RemoveAll(w.dir)
}

func (w *LocalWorkspace) cloneAndCheckout(ctx context.Context, cloneURL, baseBranch, branch string, checkoutExisting bool) error {
	args := []string{"clone", "--depth", "50"}
	if baseBranch != "" && !checkoutExisting {
		args = append(args, "--branch", baseBranch)
	} else if checkoutExisting && branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, cloneURL, w.dir)
	if out, err := runGit(ctx, "", args...); err != nil {
		return fmt.Errorf("git clone failed: %s: %w", sanitizeOutput(out), err)
	}
	// Strip credentials from origin remote immediately so no token lingers in .git/config.
	_, _ = runGit(ctx, w.dir, "remote", "set-url", "origin", redactURL(cloneURL))
	_, _ = runGit(ctx, w.dir, "config", "user.name", "issue-factory[bot]")
	_, _ = runGit(ctx, w.dir, "config", "user.email", "issue-factory[bot]@users.noreply.github.com")

	if !checkoutExisting && branch != "" {
		if out, err := runGit(ctx, w.dir, "checkout", "-b", branch); err != nil {
			return fmt.Errorf("git checkout -b %s: %s: %w", branch, out, err)
		}
	}
	return nil
}

// safePath resolves relPath inside w.dir, rejecting traversal and .git access.
func (w *LocalWorkspace) safePath(relPath string, allowDot bool) (string, error) {
	if relPath == "" && allowDot {
		return w.dir, nil
	}
	if filepath.IsAbs(relPath) {
		return "", fmt.Errorf("absolute path not allowed: %q", relPath)
	}
	cleaned := filepath.Clean(relPath)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace: %q", relPath)
	}
	parts := strings.Split(filepath.ToSlash(cleaned), "/")
	for _, p := range parts {
		if p == ".git" {
			return "", fmt.Errorf("access to .git is forbidden: %q", relPath)
		}
	}
	rootAbs, err := filepath.Abs(w.dir)
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootAbs, cleaned)
	if full != rootAbs && !strings.HasPrefix(full, rootAbs+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace root: %q", relPath)
	}
	return full, nil
}

func (w *LocalWorkspace) ReadFile(relPath string) (string, error) {
	full, err := w.safePath(relPath, false)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if len(b) > 256*1024 {
		return string(b[:256*1024]) + "\n... [truncated at 256 KiB]", nil
	}
	return string(b), nil
}

func (w *LocalWorkspace) WriteFile(relPath, content string) error {
	full, err := w.safePath(relPath, false)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

func (w *LocalWorkspace) ListFiles(relDir string) ([]string, error) {
	full, err := w.safePath(relDir, true)
	if err != nil {
		return nil, err
	}
	var files []string
	err = filepath.WalkDir(full, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(w.dir, p)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= 500 {
			return fs.SkipAll
		}
		return nil
	})
	return files, err
}

func (w *LocalWorkspace) SearchFiles(pattern string) ([]string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regex: %w", err)
	}
	var matches []string
	err = filepath.WalkDir(w.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.IsDir() && d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 512*1024 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(w.dir, p)
		lines := strings.Split(string(b), "\n")
		for idx, line := range lines {
			if re.MatchString(line) {
				matches = append(matches, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), idx+1, line))
				if len(matches) >= 100 {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return matches, err
}

// IsCommandAllowed checks for an exact argv match in the configured allowlist.
func IsCommandAllowed(argv []string, allowlist [][]string) bool {
	if len(argv) == 0 {
		return false
	}
	for _, allowed := range allowlist {
		if len(allowed) != len(argv) {
			continue
		}
		match := true
		for i := range allowed {
			if allowed[i] != argv[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// ScrubbedEnv returns a minimal environment with zero application secrets.
func (w *LocalWorkspace) ScrubbedEnv() []string {
	pathVal := os.Getenv("PATH")
	if pathVal == "" {
		pathVal = "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"
	}
	tmpDir := filepath.Join(w.dir, ".tmp")
	_ = os.MkdirAll(tmpDir, 0o750)
	env := []string{
		"PATH=" + pathVal,
		"HOME=" + tmpDir,
		"TMPDIR=" + tmpDir,
		"GOCACHE=" + filepath.Join(tmpDir, "gocache"),
	}
	if w.goModCache != "" {
		env = append(env, "GOMODCACHE="+w.goModCache)
	} else if gmc := os.Getenv("GOMODCACHE"); gmc != "" {
		env = append(env, "GOMODCACHE="+gmc)
	}
	if w.offlineGoFlags {
		env = append(env, "GOPROXY=off", "GOSUMDB=off")
	}
	return env
}

func (w *LocalWorkspace) RunCommand(ctx context.Context, argv []string) (CommandResult, error) {
	if !IsCommandAllowed(argv, w.allowedCommands) {
		return CommandResult{Argv: argv, ExitCode: -1}, fmt.Errorf("command not in repo allowlist: %v", argv)
	}
	start := time.Now()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = w.dir
	cmd.Env = w.ScrubbedEnv()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return CommandResult{Argv: argv, ExitCode: -1, Output: buf.String(), Duration: time.Since(start)}, err
		}
	}
	out := buf.String()
	if len(out) > 64*1024 {
		out = out[:64*1024] + "\n... [output truncated]"
	}
	return CommandResult{
		Argv:     argv,
		ExitCode: exitCode,
		Output:   out,
		Duration: time.Since(start),
	}, nil
}

func (w *LocalWorkspace) GitDiff(ctx context.Context) (string, error) {
	_, _ = runGit(ctx, w.dir, "add", "-N", ".")
	out, err := runGit(ctx, w.dir, "diff", "--no-color")
	if err != nil {
		return "", err
	}
	if len(out) > 128*1024 {
		out = out[:128*1024] + "\n... [diff truncated]"
	}
	return out, nil
}

func (w *LocalWorkspace) HasChanges(ctx context.Context) (bool, error) {
	out, err := runGit(ctx, w.dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// CommitAndPush stages, commits, and pushes using pushURL transiently (never persisted in .git/config).
func (w *LocalWorkspace) CommitAndPush(ctx context.Context, branch, message, pushURL string) (string, error) {
	_ = os.RemoveAll(filepath.Join(w.dir, ".tmp"))
	if out, err := runGit(ctx, w.dir, "add", "-A"); err != nil {
		return "", fmt.Errorf("git add: %s: %w", out, err)
	}
	if out, err := runGit(ctx, w.dir, "commit", "-m", message); err != nil {
		return "", fmt.Errorf("git commit: %s: %w", out, err)
	}
	sha, err := runGit(ctx, w.dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	target := "origin"
	if pushURL != "" {
		target = pushURL
	}
	if out, err := runGit(ctx, w.dir, "push", target, "HEAD:refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("git push: %s: %w", sanitizeOutput(out), err)
	}
	return strings.TrimSpace(sha), nil
}

// ContainerWorkspace runs allowlisted commands inside an ephemeral --network none container.
type ContainerWorkspace struct {
	*LocalWorkspace
	image string
}

func (c *ContainerWorkspace) RunCommand(ctx context.Context, argv []string) (CommandResult, error) {
	if !IsCommandAllowed(argv, c.allowedCommands) {
		return CommandResult{Argv: argv, ExitCode: -1}, fmt.Errorf("command not in repo allowlist: %v", argv)
	}
	img := c.image
	if img == "" {
		img = "golang:1.27.3-bookworm"
	}
	start := time.Now()
	dockerArgs := []string{
		"run", "--rm",
		"--network", "none",
		"--read-only",
		"--tmpfs", "/tmp:rw,size=256m",
		"-v", c.dir + ":/workspace",
		"-w", "/workspace",
		img,
	}
	dockerArgs = append(dockerArgs, argv...)
	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return CommandResult{Argv: argv, ExitCode: -1, Output: buf.String(), Duration: time.Since(start)}, err
		}
	}
	return CommandResult{
		Argv:     argv,
		ExitCode: exitCode,
		Output:   buf.String(),
		Duration: time.Since(start),
	}, nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func redactURL(raw string) string {
	if i := strings.Index(raw, "://"); i != -1 {
		rest := raw[i+3:]
		if at := strings.Index(rest, "@"); at != -1 {
			return raw[:i+3] + rest[at+1:]
		}
	}
	return raw
}

func sanitizeOutput(s string) string {
	re := regexp.MustCompile(`x-access-token:[^@\s]+@`)
	return re.ReplaceAllString(s, "x-access-token:[REDACTED]@")
}
