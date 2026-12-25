package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ========== EditFileTool 基本属性 ==========

// TestEditFileTool_Name 验证工具名称是否正确。
func TestEditFileTool_Name(t *testing.T) {
	tool := EditFileTool{}
	if got := tool.Name(); got != "edit_file" {
		t.Errorf("tool.Name() = %q, want %q", got, "edit_file")
	}
}

// TestEditFileTool_Description 验证描述不为空。
func TestEditFileTool_Description(t *testing.T) {
	tool := EditFileTool{}
	if desc := tool.Description(); desc == "" {
		t.Error("tool.Description() should not be empty")
	}
}

// TestEditFileTool_Parameters 验证参数 schema 是否正确。
func TestEditFileTool_Parameters(t *testing.T) {
	tool := EditFileTool{}
	params := tool.Parameters()

	if params["type"] != "object" {
		t.Errorf("params type = %q, want %q", params["type"], "object")
	}

	props, ok := params["properties"].(map[string]any)
	if !ok {
		t.Fatal("params.properties missing or wrong type")
	}
	for _, key := range []string{"filename", "content", "old_string", "new_string", "replace_all"} {
		if _, exists := props[key]; !exists {
			t.Errorf("params.properties missing key: %s", key)
		}
	}

	required, ok := params["required"].([]string)
	if !ok {
		t.Fatal("params.required missing or wrong type")
	}
	requiredSet := make(map[string]bool)
	for _, r := range required {
		requiredSet[r] = true
	}
	if !requiredSet["filename"] {
		t.Error("params.required should contain 'filename'")
	}
	if requiredSet["content"] {
		t.Error("params.required should not require content because old_string/new_string is an alternative")
	}
}

// ========== EditFileTool.Call 功能测试 ==========

// TestEditFileTool_Call_Success 验证编辑已存在的文件。
func TestEditFileTool_Call_Success(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "edit.txt")
	if err := os.WriteFile(testFile, []byte("old content"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "edit.txt",
		"content":  "new content",
	}
	result := tool.Call(args, ctx)

	if !result.Ok {
		t.Fatalf("expected success, got error: %s", result.Content)
	}
	if result.IsError {
		t.Error("success case should have IsError = false")
	}

	// 验证文件内容已更新。
	data, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("failed to read file after edit: %v", err)
	}
	if string(data) != "new content" {
		t.Errorf("file content = %q, want %q", string(data), "new content")
	}
}

// TestEditFileTool_Call_ShorterContentTruncatesFile 验证较短的新内容不会残留旧文件尾部。
func TestEditFileTool_Call_ShorterContentTruncatesFile(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "shorten.txt")
	if err := os.WriteFile(testFile, []byte("first line\nsecond line\nthird line\n"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "shorten.txt",
		"content":  "x\n",
	}
	result := tool.Call(args, ctx)
	if !result.Ok {
		t.Fatalf("expected success, got error: %s", result.Content)
	}

	data, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("failed to read file after edit: %v", err)
	}
	if string(data) != "x\n" {
		t.Errorf("file content = %q, want %q", string(data), "x\n")
	}
}

// TestEditFileTool_Call_FileNotExist 验证文件不存在时的错误。
func TestEditFileTool_Call_FileNotExist(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	args := map[string]any{
		"filename": "nonexistent.txt",
		"content":  "some content",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure for nonexistent file")
	}
	if !result.IsError {
		t.Error("expected IsError = true for nonexistent file")
	}
	if !strings.Contains(result.Content, "does not exist") {
		t.Errorf("error message should mention file does not exist, got: %s", result.Content)
	}
}

// TestEditFileTool_Call_MissingFilename 验证 filename 参数缺失时的错误。
func TestEditFileTool_Call_MissingFilename(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	args := map[string]any{
		"content": "some content",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when filename is missing")
	}
	if !result.IsError {
		t.Error("expected IsError = true when filename is missing")
	}
}

// TestEditFileTool_Call_EmptyFilename 验证 filename 为空字符串时的错误。
func TestEditFileTool_Call_EmptyFilename(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	args := map[string]any{
		"filename": "",
		"content":  "some content",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when filename is empty")
	}
	if !result.IsError {
		t.Error("expected IsError = true when filename is empty")
	}
}

// TestEditFileTool_Call_FilenameWrongType 验证 filename 不是字符串时的错误。
func TestEditFileTool_Call_FilenameWrongType(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	args := map[string]any{
		"filename": 12345,
		"content":  "some content",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when filename type is wrong")
	}
	if !result.IsError {
		t.Error("expected IsError = true when filename type is wrong")
	}
}

// TestEditFileTool_Call_MissingContent 验证 content 参数缺失时的错误。
func TestEditFileTool_Call_MissingContent(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "missing_content.txt")
	if err := os.WriteFile(testFile, []byte("old"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "missing_content.txt",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when content is missing")
	}
	if !result.IsError {
		t.Error("expected IsError = true when content is missing")
	}
}

// TestEditFileTool_Call_EmptyContent 验证 content 为空字符串时的错误。
func TestEditFileTool_Call_EmptyContent(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "empty_content.txt")
	if err := os.WriteFile(testFile, []byte("old"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "empty_content.txt",
		"content":  "",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when content is empty")
	}
	if !result.IsError {
		t.Error("expected IsError = true when content is empty")
	}
}

// TestEditFileTool_Call_ContentWrongType 验证 content 不是字符串时的错误。
func TestEditFileTool_Call_ContentWrongType(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "wrong_type.txt")
	if err := os.WriteFile(testFile, []byte("old"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "wrong_type.txt",
		"content":  42,
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure when content type is wrong")
	}
	if !result.IsError {
		t.Error("expected IsError = true when content type is wrong")
	}
}

// TestEditFileTool_Call_PathTraversal 验证路径遍历尝试被阻止。
func TestEditFileTool_Call_PathTraversal(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	args := map[string]any{
		"filename": "../../etc/passwd",
		"content":  "malicious",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure for path traversal")
	}
	if !result.IsError {
		t.Error("expected IsError = true for path traversal")
	}
}

// TestEditFileTool_Call_AbsolutePathEscape 验证 workDir 之外的绝对路径被阻止。
func TestEditFileTool_Call_AbsolutePathEscape(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	outsideFile := filepath.Join(os.TempDir(), "secret.txt")
	args := map[string]any{
		"filename": outsideFile,
		"content":  "malicious",
	}
	result := tool.Call(args, ctx)

	if result.Ok {
		t.Error("expected failure for absolute path escape")
	}
	if !result.IsError {
		t.Error("expected IsError = true for absolute path escape")
	}
}

// TestEditFileTool_Call_UnicodeContent 验证使用 Unicode 内容进行编辑。
func TestEditFileTool_Call_UnicodeContent(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "unicode_edit.txt")
	if err := os.WriteFile(testFile, []byte("old"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	unicodeContent := "你好世界 🌍\nUnicode edit content"
	args := map[string]any{
		"filename": "unicode_edit.txt",
		"content":  unicodeContent,
	}
	result := tool.Call(args, ctx)

	if !result.Ok {
		t.Fatalf("expected success, got error: %s", result.Content)
	}

	data, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("failed to read file after edit: %v", err)
	}
	if string(data) != unicodeContent {
		t.Errorf("file content = %q, want %q", string(data), unicodeContent)
	}
}

// TestEditFileTool_Call_LargeContent 验证使用较大内容进行编辑。
func TestEditFileTool_Call_LargeContent(t *testing.T) {
	workDir := t.TempDir()
	tool := EditFileTool{}
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "large_edit.txt")
	if err := os.WriteFile(testFile, []byte("old"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	largeContent := make([]byte, 1024*1024) // 1 MB
	for i := range largeContent {
		largeContent[i] = byte('A' + (i % 26))
	}

	args := map[string]any{
		"filename": "large_edit.txt",
		"content":  string(largeContent),
	}
	result := tool.Call(args, ctx)

	if !result.Ok {
		t.Fatalf("expected success, got error: %s", result.Content)
	}

	data, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("failed to read file after edit: %v", err)
	}
	if len(data) != len(largeContent) {
		t.Errorf("file size = %d, want %d", len(data), len(largeContent))
	}
}

// ========== 注册器集成 ==========

// TestEditFileTool_ViaRegistry 验证通过注册器执行。
func TestEditFileTool_ViaRegistry(t *testing.T) {
	workDir := t.TempDir()
	registry := NewToolRegister()
	registry.Register(EditFileTool{})
	ctx := &ToolContext{WorkPath: workDir}

	testFile := filepath.Join(workDir, "registry_edit.txt")
	if err := os.WriteFile(testFile, []byte("old registry"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	args := map[string]any{
		"filename": "registry_edit.txt",
		"content":  "via registry",
	}
	result := registry.RunTool("edit_file", args, ctx)

	if !result.Ok {
		t.Fatalf("expected success via registry, got error: %s", result.Content)
	}

	data, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("failed to read file after registry edit: %v", err)
	}
	if string(data) != "via registry" {
		t.Errorf("file content = %q, want %q", string(data), "via registry")
	}
}

// TestEditFileTool_PatchUnique 验证 old_string/new_string 只替换唯一匹配。
func TestEditFileTool_PatchUnique(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "patch.py")
	if err := os.WriteFile(target, []byte("a = 1\nb = 2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	result := (EditFileTool{}).Call(map[string]any{
		"filename": "patch.py", "old_string": "b = 2", "new_string": "b = 3",
	}, &ToolContext{WorkPath: workDir})
	if !result.Ok {
		t.Fatalf("patch failed: %s", result.Content)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "a = 1\nb = 3\n" {
		t.Fatalf("content = %q", data)
	}
}

// TestEditFileTool_PatchRejectsMultipleMatches 验证多处匹配默认拒绝。
func TestEditFileTool_PatchRejectsMultipleMatches(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "multi.txt")
	if err := os.WriteFile(target, []byte("x\nx\n"), 0644); err != nil {
		t.Fatal(err)
	}
	result := (EditFileTool{}).Call(map[string]any{
		"filename": "multi.txt", "old_string": "x", "new_string": "y",
	}, &ToolContext{WorkPath: workDir})
	if result.Ok || !result.IsError {
		t.Fatalf("expected multiple-match error, got %+v", result)
	}
}

// TestEditFileTool_PatchReplaceAll 验证 replace_all 替换全部匹配。
func TestEditFileTool_PatchReplaceAll(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "all.txt")
	if err := os.WriteFile(target, []byte("x\nx\n"), 0644); err != nil {
		t.Fatal(err)
	}
	result := (EditFileTool{}).Call(map[string]any{
		"filename": "all.txt", "old_string": "x", "new_string": "y", "replace_all": true,
	}, &ToolContext{WorkPath: workDir})
	if !result.Ok {
		t.Fatalf("replace_all failed: %s", result.Content)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "y\ny\n" {
		t.Fatalf("content = %q", data)
	}
}

// TestEditFileTool_PatchDeleteText 验证 new_string 为空时删除匹配文本。
func TestEditFileTool_PatchDeleteText(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "delete.txt")
	if err := os.WriteFile(target, []byte("keep\nremove me\n"), 0644); err != nil {
		t.Fatal(err)
	}
	result := (EditFileTool{}).Call(map[string]any{
		"filename": "delete.txt", "old_string": "remove me\n", "new_string": "",
	}, &ToolContext{WorkPath: workDir})
	if !result.Ok {
		t.Fatalf("delete patch failed: %s", result.Content)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep\n" {
		t.Fatalf("content = %q", data)
	}
}

// TestEditFileTool_PatchNotFound 验证 old_string 不存在时返回错误。
func TestEditFileTool_PatchNotFound(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "missing.txt")
	if err := os.WriteFile(target, []byte("abc"), 0644); err != nil {
		t.Fatal(err)
	}
	result := (EditFileTool{}).Call(map[string]any{
		"filename": "missing.txt", "old_string": "zzz", "new_string": "y",
	}, &ToolContext{WorkPath: workDir})
	if result.Ok || !result.IsError {
		t.Fatalf("expected not-found error, got %+v", result)
	}
}
