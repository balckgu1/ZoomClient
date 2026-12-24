// tools/fileop_test.go
//
// ExtractFileOp 的单元测试：工具筛选、路径键兼容、行数口径与异常参数兜底。
package tools

import "testing"

// TestExtractFileOpBasic  write_file/edit_file 提取路径与行数，其它工具返回 nil。
func TestExtractFileOpBasic(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		args      map[string]interface{}
		wantPath  string
		wantLines int
		wantNil   bool
	}{
		{"write 三行", "write_file", map[string]interface{}{"filename": "a.go", "content": "a\nb\nc"}, "a.go", 3, false},
		{"write 尾换行不多加一行", "write_file", map[string]interface{}{"filename": "a.go", "content": "a\nb\n"}, "a.go", 2, false},
		{"edit 无 content 行数为 0", "edit_file", map[string]interface{}{"filename": "b.go"}, "b.go", 0, false},
		{"path 键兼容", "write_file", map[string]interface{}{"path": "c.go", "content": "x"}, "c.go", 1, false},
		{"file 键兼容", "edit_file", map[string]interface{}{"file": "d.go"}, "d.go", 0, false},
		{"非写文件工具", "read_file", map[string]interface{}{"filename": "a.go"}, "", 0, true},
		{"缺路径", "write_file", map[string]interface{}{"content": "x"}, "", 0, true},
		{"路径类型不符", "write_file", map[string]interface{}{"filename": 123}, "", 0, true},
		{"空路径", "write_file", map[string]interface{}{"filename": ""}, "", 0, true},
		{"空参数", "write_file", map[string]interface{}{}, "", 0, true},
		{"content 类型不符", "write_file", map[string]interface{}{"filename": "a.go", "content": 42}, "a.go", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractFileOp(tc.tool, tc.args)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("应为 nil，实际 %+v", got)
				}
				return
			}
			if got == nil || got.Path != tc.wantPath || got.Lines != tc.wantLines {
				t.Fatalf("期望 {%s %d}，实际 %+v", tc.wantPath, tc.wantLines, got)
			}
		})
	}
}

// TestExtractFileOpLongContent 长内容（远超预览截断长度）仍能正确计行，
// 回归保护"实时变更卡依赖完整参数提取"这一修复。
func TestExtractFileOpLongContent(t *testing.T) {
	content := ""
	for i := 0; i < 500; i++ {
		content += "中文内容行\n"
	}
	got := ExtractFileOp("write_file", map[string]interface{}{"filename": "long.md", "content": content})
	if got == nil || got.Lines != 500 {
		t.Fatalf("期望 500 行，实际 %+v", got)
	}
}
