package protodiag

import "testing"

func TestFormatQuarantineReasonZH_ParserAndDiagnostics(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unexpected-eof",
			raw:  "L10:1 syntax error: unexpected EOF",
			want: "第 10 行第 1 列：语法错误：文件意外结束（EOF）",
		},
		{
			name: "file-not-found-quoted",
			raw:  `file "common/Base.proto" not found`,
			want: `找不到导入文件 "common/Base.proto"`,
		},
		{
			name: "unterminated-string-literal",
			raw:  "L4:8 syntax error: unterminated string literal",
			want: "第 4 行第 8 列：语法错误：存在未闭合的字符串字面量",
		},
		{
			name: "unterminated-block-comment",
			raw:  "L2:1 unterminated block comment",
			want: "第 2 行第 1 列：语法错误：存在未闭合的块注释",
		},
		{
			name: "expected-token",
			raw:  "L5:3 expected ';'",
			want: "第 5 行第 3 列：语法错误：期望 ';'",
		},
		{
			name: "invalid-syntax",
			raw:  "L1:1 invalid syntax",
			want: "第 1 行第 1 列：语法格式无效",
		},
		{
			name: "invalid-number",
			raw:  "L6:12 invalid number",
			want: "第 6 行第 12 列：数字字面量格式无效",
		},
		{
			name: "could-not-parse",
			raw:  "could not parse option value",
			want: "无法解析 option value",
		},
		{
			name: "collect-quarantined",
			raw:  "COLLECT_QUARANTINED: 采集阶段隔离",
			want: "采集阶段隔离：采集阶段隔离",
		},
		{
			name: "bundle-unmatched",
			raw:  "BUNDLE_UNMATCHED: foo/bar.proto 未匹配契约包",
			want: "未匹配契约包：foo/bar.proto 未匹配契约包",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatQuarantineReasonZH(tc.raw)
			if got != tc.want {
				t.Fatalf("FormatQuarantineReasonZH(%q)\n got: %q\nwant: %q", tc.raw, got, tc.want)
			}
		})
	}
}
