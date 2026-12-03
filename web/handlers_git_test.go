// web/handlers_git_test.go
//
// collectGitStatus 的单元测试：在临时目录搭建真实 git 仓库，
// 覆盖非仓库、干净仓库、修改/新增/未跟踪文件与增删行数统计。
package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gitAvailable 报告测试环境是否有 git 可执行文件。
func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// initTestRepo 在 dir 初始化一个带首次提交的 git 仓库。
func initTestRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\nline2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
}

func TestCollectGitStatus_NotRepo(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git 不可用，跳过")
	}
	dir := t.TempDir()
	resp := collectGitStatus(dir)
	if resp.IsRepo {
		t.Fatalf("非仓库目录 IsRepo 应为 false")
	}
}

func TestCollectGitStatus_EmptyDir(t *testing.T) {
	resp := collectGitStatus("")
	if resp.IsRepo {
		t.Fatalf("空路径 IsRepo 应为 false")
	}
}

func TestCollectGitStatus_CleanRepo(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git 不可用，跳过")
	}
	dir := t.TempDir()
	initTestRepo(t, dir)
	resp := collectGitStatus(dir)
	if !resp.IsRepo {
		t.Fatalf("IsRepo 应为 true")
	}
	if resp.Branch != "main" {
		t.Fatalf("Branch = %q，期望 main", resp.Branch)
	}
	if len(resp.Files) != 0 || resp.Added != 0 || resp.Deleted != 0 {
		t.Fatalf("干净仓库应无变更，got %+v", resp)
	}
}

func TestCollectGitStatus_Changes(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git 不可用，跳过")
	}
	dir := t.TempDir()
	initTestRepo(t, dir)

	// 修改已跟踪文件：替换两行为三行（+3 -2）
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x\ny\nz\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// 未跟踪新文件
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}

	resp := collectGitStatus(dir)
	if !resp.IsRepo {
		t.Fatalf("IsRepo 应为 true")
	}
	if len(resp.Files) != 2 {
		t.Fatalf("期望 2 个变更文件，got %d: %+v", len(resp.Files), resp.Files)
	}
	byPath := map[string]gitFile{}
	for _, f := range resp.Files {
		byPath[f.Path] = f
	}
	a, ok := byPath["a.txt"]
	if !ok || a.Status != "modified" {
		t.Fatalf("a.txt 应为 modified，got %+v", a)
	}
	if a.Added != 3 || a.Deleted != 2 {
		t.Fatalf("a.txt 增删行数 = +%d -%d，期望 +3 -2", a.Added, a.Deleted)
	}
	n, ok := byPath["new.txt"]
	if !ok || n.Status != "untracked" {
		t.Fatalf("new.txt 应为 untracked，got %+v", n)
	}
	if resp.Added != 3 || resp.Deleted != 2 {
		t.Fatalf("汇总 = +%d -%d，期望 +3 -2", resp.Added, resp.Deleted)
	}
}

func TestCollectGitStatus_DeletedFile(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git 不可用，跳过")
	}
	dir := t.TempDir()
	initTestRepo(t, dir)
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	resp := collectGitStatus(dir)
	if len(resp.Files) != 1 || resp.Files[0].Status != "deleted" {
		t.Fatalf("期望 1 个 deleted 文件，got %+v", resp.Files)
	}
	if resp.Deleted != 2 {
		t.Fatalf("Deleted = %d，期望 2", resp.Deleted)
	}
}