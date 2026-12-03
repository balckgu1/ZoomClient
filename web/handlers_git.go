// web/handlers_git.go
//
// 只读 Git 状态端点：为桌面工作台右侧上下文栏提供分支、变更文件与增删行数。
// 全部信息来自只读 git 子命令（rev-parse / status / diff --numstat），
// 不执行任何会改动仓库或索引的操作。
package web

import (
	"context"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"zoomClient/tools"
)

// gitFile 单个变更文件的展示信息。
// status 取值：modified / added / deleted / renamed / untracked。
type gitFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
}

// gitStatusResponse GET /api/git/status 的响应体。
// is_repo 为 false 时其余字段为零值，前端据此渲染"非 Git 仓库"空态。
type gitStatusResponse struct {
	IsRepo  bool      `json:"is_repo"`
	Branch  string    `json:"branch"`
	Files   []gitFile `json:"files"`
	Added   int       `json:"added"`
	Deleted int       `json:"deleted"`
}

// runGit 在指定目录执行只读 git 命令，带超时保护，返回修剪后的 stdout。
func runGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// 桌面 GUI 模式下隐藏 git 子进程的控制台窗口，避免刷新右栏时闪 cmd 框
	tools.HideConsole(cmd)
	// 关闭分页器与可选锁，避免只读命令在异常仓库状态下挂起
	cmd.Env = append(cmd.Environ(), "GIT_PAGER=cat", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	// 只修剪尾部换行：porcelain 输出的首列可能是空格（如 " D path"），
	// 整体 TrimSpace 会吃掉 X 列导致路径错位。
	return strings.TrimRight(string(out), "\r\n"), err
}

// atoiLines 解析 numstat 的增删列；二进制文件为 "-"，解析失败按 0 行处理。
func atoiLines(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// collectGitStatus 汇总工作目录的 git 状态。非仓库 / git 缺失时返回 IsRepo=false。
func collectGitStatus(dir string) gitStatusResponse {
	resp := gitStatusResponse{Files: []gitFile{}}
	if dir == "" {
		return resp
	}
	// 确认目录位于 git 仓库内（子目录也算）
	if _, err := runGit(dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return resp
	}
	resp.IsRepo = true

	// 分支名；detached HEAD 时回退为短提交号
	if branch, err := runGit(dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if branch == "HEAD" {
			if sha, err2 := runGit(dir, "rev-parse", "--short", "HEAD"); err2 == nil {
				branch = sha
			}
		}
		resp.Branch = branch
	}

	// 已跟踪文件的增删行数（工作区 + 暂存区相对 HEAD）
	numstat := map[string][2]int{}
	if out, err := runGit(dir, "diff", "--numstat", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				continue
			}
			// 二进制文件 numstat 为 "-"，按 0 行处理
			add, del := atoiLines(fields[0]), atoiLines(fields[1])
			numstat[fields[2]] = [2]int{add, del}
		}
	} else {
		// 无 HEAD（空仓库）时退回只读暂存区
		if out, err2 := runGit(dir, "diff", "--numstat", "--cached"); err2 == nil {
			for _, line := range strings.Split(out, "\n") {
				fields := strings.Fields(line)
				if len(fields) < 3 {
					continue
				}
				add, del := atoiLines(fields[0]), atoiLines(fields[1])
				numstat[fields[2]] = [2]int{add, del}
			}
		}
	}

	// porcelain 状态列表：XY 两列 + 路径
	if out, err := runGit(dir, "status", "--porcelain"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if len(line) < 4 {
				continue
			}
			xy := line[:2]
			path := strings.TrimSpace(line[3:])
			// 重命名形如 "old -> new"，展示新路径
			if idx := strings.Index(path, " -> "); idx >= 0 {
				path = path[idx+4:]
			}
			path = strings.Trim(path, "\"")
			status := "modified"
			switch {
			case xy == "??":
				status = "untracked"
			case strings.Contains(xy, "A"):
				status = "added"
			case strings.Contains(xy, "D"):
				status = "deleted"
			case strings.Contains(xy, "R"):
				status = "renamed"
			}
			f := gitFile{Path: path, Status: status}
			if ns, ok := numstat[path]; ok {
				f.Added, f.Deleted = ns[0], ns[1]
			}
			resp.Added += f.Added
			resp.Deleted += f.Deleted
			resp.Files = append(resp.Files, f)
		}
	}
	return resp
}

// handleGitStatus 处理 GET /api/git/status：返回当前工作目录的只读 git 快照。
func (s *Server) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, collectGitStatus(s.session.WorkDir()))
}