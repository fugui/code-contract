package gitclient

import "testing"

func TestFormatQuarantineReasonZH(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "empty",
			raw:  "   ",
			want: "",
		},
		{
			name: "genuinely-missing",
			raw:  "genuinely-missing (file does not exist in any repo): mcomm/mdd/GtCommon.proto",
			want: "依赖文件缺失：全平台所有仓库均未找到 mcomm/mdd/GtCommon.proto",
		},
		{
			name: "genuinely-missing-bare",
			raw:  "genuinely-missing",
			want: "依赖文件缺失（全平台所有仓库均未找到）",
		},
		{
			name: "unresolved-alias-with-more",
			raw:  "unresolved-alias (import: x/Foo.proto, candidates: a/Foo.proto, b/Foo.proto, c/Foo.proto, ...(+2))",
			want: "导入路径存在多候选冲突：引用 x/Foo.proto 无法唯一匹配（候选：a/Foo.proto, b/Foo.proto, c/Foo.proto, 等（另含 2 个候选））",
		},
		{
			name: "cascade-victim-with-symbol-collision",
			raw:  `cascade-victim (dep: sw/OptionsExtensions.proto, root_reason: L7:22 symbol "range" already defined at testbench/lt_include/sw/OptionsExtensions.proto:7:22)`,
			want: `受上游依赖连带隔离：依赖 sw/OptionsExtensions.proto 已隔离（根因：第 7 行第 22 列：符号 "range" 重复定义（首次定义位置：testbench/lt_include/sw/OptionsExtensions.proto:7:22））`,
		},
		{
			name: "cascade-victim-with-missing-and-stage",
			raw:  "cascade-victim (dep: app/RootCaller.proto, root_reason: genuinely-missing (file does not exist in any repo): sw/Missing.proto)",
			want: "受上游依赖连带隔离：依赖 app/RootCaller.proto 已隔离（根因：依赖文件缺失：全平台所有仓库均未找到 sw/Missing.proto）",
		},
		{
			name: "cascade-victim-stage-fallback",
			raw:  "cascade-victim (dep: app/Bad.proto, root_reason: NORMALIZE)",
			want: "受上游依赖连带隔离：依赖 app/Bad.proto 已隔离（根因：清洗规范化阶段已隔离）",
		},
		{
			name: "shadow-symbol-collision",
			raw:  "shadow-symbol-collision (winner: sw/BasicTypeMsg.proto, symbol: VoidType)",
			want: `影子副本符号冲突：符号 "VoidType" 与权威文件 sw/BasicTypeMsg.proto 重复定义，已隔离本副本`,
		},
		{
			name: "superseded-by-active-copy",
			raw:  "superseded-by-active-copy (active_repo: swp-repo, prev_reason: genuinely-missing (file does not exist in any repo): old/Missing.proto)",
			want: "已被有效副本取代：仓库 swp-repo 已有正常副本（原原因：依赖文件缺失：全平台所有仓库均未找到 old/Missing.proto）",
		},
		{
			name: "intra-bundle-path-conflict",
			raw:  "INTRA_BUNDLE_PATH_CONFLICT: 同 Bundle 逻辑路径 sw/Msg.proto 与 pg/Msg.proto 冲突，已保留可区分坐标 sw/dup.proto",
			want: "同契约包路径冲突：同契约包逻辑路径 sw/Msg.proto 与 pg/Msg.proto 冲突，已保留可区分坐标 sw/dup.proto",
		},
		{
			name: "parse-failed-nested",
			raw:  "PARSE_FAILED: L3:10 syntax error: unexpected ';', expecting '}'",
			want: "语法解析失败：第 3 行第 10 列：语法错误：意外的 ';'，期望 '}'",
		},
		{
			name: "lfs-pointer",
			raw:  "LFS_POINTER",
			want: "Git LFS 指针文件（非真实 Proto 源码）",
		},
		{
			name: "manual-arbitration-prefix",
			raw:  "人工仲裁文件编译失败，请复核仲裁: L12:5 field req: unknown type FooMsg",
			want: `人工仲裁文件编译失败（请复核仲裁）：第 12 行第 5 列：字段 req：引用了未定义的类型 "FooMsg"`,
		},
		{
			name: "import-cycle",
			raw:  "import cycle encountered: file a/B.proto transitively imports itself",
			want: "检测到循环导入：文件 a/B.proto 间接导入了自身",
		},
		{
			name: "unknown-request-type",
			raw:  "method DemoSvc.Call: unknown request type pkg.ReqMsg",
			want: `方法 DemoSvc.Call：引用了未定义的请求类型 "pkg.ReqMsg"`,
		},
		{
			name: "unknown-response-type",
			raw:  "method DemoSvc.Call: unknown response type pkg.RspMsg; resolved to .pkg.RspMsg which is not defined; consider using a leading dot",
			want: `方法 DemoSvc.Call：引用了未定义的响应类型 "pkg.RspMsg"（解析为 .pkg.RspMsg 但未定义）`,
		},
		{
			name: "duplicate-field-tag",
			raw:  "message DemoMsg: fields id and name both have the same tag 1",
			want: "消息 DemoMsg：字段 id 与 name 使用了重复的字段编号 1",
		},
		{
			name: "proto3-required-label",
			raw:  "field DemoMsg.id: label 'required' is not allowed in proto3 or editions",
			want: "字段 DemoMsg.id：proto3 或 editions 不允许使用 required 修饰符",
		},
		{
			name: "already-chinese-passthrough",
			raw:  "R8 达到轮次上限，保守回退历史隔离态待复核",
			want: "R8 达到轮次上限，保守回退历史隔离态待复核",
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

func TestFormatQuarantineReasonZH_DepthGuard(t *testing.T) {
	nested := "genuinely-missing"
	for i := 0; i < 8; i++ {
		nested = "cascade-victim (dep: a.proto, root_reason: " + nested + ")"
	}
	got := FormatQuarantineReasonZH(nested)
	if got == "" || got == nested {
		t.Fatalf("expected truncated/translated string with depth guard, got %q", got)
	}
}

func TestPopulateQuarantinedReasonsZH(t *testing.T) {
	rep := &PoolReconcileReport{
		Quarantined: []PoolQuarantinedEntry{
			{
				LogicalPath: "app/A.proto",
				Reason:      "genuinely-missing (file does not exist in any repo): base/Missing.proto",
			},
			{
				LogicalPath: "app/Empty.proto",
				Reason:      "",
			},
		},
	}
	PopulateQuarantinedReasonsZH(rep)
	if rep.Quarantined[0].ReasonZH != "依赖文件缺失：全平台所有仓库均未找到 base/Missing.proto" {
		t.Fatalf("unexpected ReasonZH: %q", rep.Quarantined[0].ReasonZH)
	}
	if rep.Quarantined[0].Reason != "genuinely-missing (file does not exist in any repo): base/Missing.proto" {
		t.Fatalf("raw Reason must stay intact, got %q", rep.Quarantined[0].Reason)
	}
	if rep.Quarantined[1].ReasonZH != "" {
		t.Fatalf("expected empty ReasonZH for empty Reason, got %q", rep.Quarantined[1].ReasonZH)
	}
}
