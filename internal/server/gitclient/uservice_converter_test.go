package gitclient

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"code-contract/models"
)

func TestUServiceConverter_SyntaxCommentAware_ImportsAndMetadata(t *testing.T) {
	ctx := context.Background()
	defCfg := DefaultGovernanceConfig()
	defCfg.Global.DefaultSyntax = "auto"
	norm := NewRuleBasedNormalizer(&defCfg)

	if norm.Version() != "rule-normalizer/v2" {
		t.Fatalf("expected normalizer version rule-normalizer/v2, got %s", norm.Version())
	}

	raw := `// 文件注释中提到 uService FakeInLineComment { interface IgnoreMe(Req); }
/*
   块注释中提到
   uService FakeInBlockComment {
       interface IgnoreBlock(Req) return (Rep);
   }
*/
package ws.wsttp;

import 'sw/pg/CommonMsg.proto'
import "ws/wsttp/pg/WSTTPMsg.proto";

uService PSRSMCImpl
{
    import "ws/wsttp/pg/ExtraInside.proto";
    import 'ws/wsttp/pg/WSTTPMsg.proto'
    interface QueryStatus(QueryReq) return (QueryRep) (timeout:5000);
    interface MultiLineCall(
        LongReq
    ) return (
        LongRep
    ) (timeout:3000);
    interface FireEvent(EventMsg) (event);
    interface NotifyOnly(NotifyMsg);
    interface UseVoid(VoidType) return (VoidType);
    unrecognized_directive foo_bar;
}
`
	repo := models.GitRepo{
		ID:             1,
		Name:           "wsttp-repo",
		PlatformRepoID: 101,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	aux := BuildEffectiveRepoAuxJSON(repo, &defCfg)
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo: repo,
		Files: map[string][]byte{
			"pg/PSRSMCImpl.proto": []byte(raw),
		},
		AuxConfigJSON: aux,
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}

	res := out.Files["pg/PSRSMCImpl.proto"]
	if !res.IsUServiceSource {
		t.Fatalf("expected PSRSMCImpl.proto (without Service in filename) to be identified as uService source")
	}
	if res.CleanRelPath != "PSRSMCImpl.proto" {
		t.Fatalf("expected flattened CleanRelPath PSRSMCImpl.proto, got %q", res.CleanRelPath)
	}
	clean := string(res.CleanContent)

	// 1. auto default_syntax for uService -> proto2
	if !strings.Contains(clean, `syntax = "proto2";`) {
		t.Fatalf("expected syntax = \"proto2\"; for uService, got:\n%s", clean)
	}
	// 2. Comments containing uService must remain intact and NOT converted to service
	if !strings.Contains(clean, "uService FakeInLineComment") || !strings.Contains(clean, "uService FakeInBlockComment") {
		t.Fatalf("comments were unexpectedly modified:\n%s", clean)
	}
	// 3. uService -> service
	if !strings.Contains(clean, "service PSRSMCImpl") {
		t.Fatalf("expected service PSRSMCImpl, got:\n%s", clean)
	}
	// 4. interface -> rpc & metadata comments
	if !strings.Contains(clean, "rpc QueryStatus(QueryReq) returns (QueryRep); // @uservice: timeout:5000") {
		t.Fatalf("expected converted QueryStatus rpc with @uservice comment, got:\n%s", clean)
	}
	if !strings.Contains(clean, "rpc MultiLineCall(LongReq) returns (LongRep); // @uservice: timeout:3000") {
		t.Fatalf("expected converted multiline interface, got:\n%s", clean)
	}
	if !strings.Contains(clean, "rpc FireEvent(EventMsg) returns (google.protobuf.Empty); // @uservice: event") {
		t.Fatalf("expected oneway event rpc with Empty, got:\n%s", clean)
	}
	if !strings.Contains(clean, "rpc NotifyOnly(NotifyMsg) returns (google.protobuf.Empty);") {
		t.Fatalf("expected oneway rpc with Empty, got:\n%s", clean)
	}
	// 5. Hoisted block imports, deduplicated, single-quoted/semicolon-fixed, and /pg stripped!
	if strings.Count(clean, `import "ws/wsttp/WSTTPMsg.proto";`) != 1 {
		t.Fatalf("expected deduplicated single import ws/wsttp/WSTTPMsg.proto, got:\n%s", clean)
	}
	for _, expectedImp := range []string{
		`import "sw/CommonMsg.proto";`,
		`import "ws/wsttp/ExtraInside.proto";`,
		`import "google/protobuf/empty.proto";`,
		`import "sw/BasicTypeMsg.proto";`,
	} {
		if !strings.Contains(clean, expectedImp) {
			t.Fatalf("expected %s in cleaned proto:\n%s", expectedImp, clean)
		}
	}
	// 6. Unrecognized statement protected as // UNCONVERTED + WARNING diag
	if !strings.Contains(clean, "// UNCONVERTED: unrecognized_directive foo_bar;") {
		t.Fatalf("expected UNCONVERTED comment protection, got:\n%s", clean)
	}
	hasWarn := false
	for _, d := range res.Diagnostics {
		if d.Severity == "WARNING" && d.RuleID == NormRuleUServiceConvert {
			hasWarn = true
		}
	}
	if !hasWarn {
		t.Fatalf("expected WARNING diagnostic from NORM-006, got %+v", res.Diagnostics)
	}

	// 7. Must pass ParseProtoSyntaxOnly!
	gate := ParseProtoSyntaxOnly("PSRSMCImpl.proto", res.CleanContent)
	if !gate.Passed {
		t.Fatalf("expected ParseProtoSyntaxOnly to pass, got %s\nclean:\n%s", gate.ErrorSummary, clean)
	}

	// 8. Verify line_map accuracy: rpc QueryStatus line maps back to original raw line of interface QueryStatus
	rawLines := strings.Split(raw, "\n")
	rawQueryLine := 0
	for idx, l := range rawLines {
		if strings.Contains(l, "interface QueryStatus") {
			rawQueryLine = idx + 1
			break
		}
	}
	cleanLines := strings.Split(clean, "\n")
	cleanQueryLine := 0
	for idx, l := range cleanLines {
		if strings.Contains(l, "rpc QueryStatus") {
			cleanQueryLine = idx + 1
			break
		}
	}
	if rawQueryLine == 0 || cleanQueryLine == 0 || res.LineMap[cleanQueryLine] != rawQueryLine {
		t.Fatalf("expected line_map[%d] == %d, got %d (lineMap=%v)", cleanQueryLine, rawQueryLine, res.LineMap[cleanQueryLine], res.LineMap)
	}

	// 9. Message-only file named *Service.proto must NOT be flagged as IsUServiceSource
	msgOnlyOut, err := norm.Normalize(ctx, NormalizeInput{
		Repo: repo,
		Files: map[string][]byte{
			"pg/OrderService.proto": []byte("package order.v1;\nmessage OrderServiceMsg { required string id = 1; }\n"),
		},
		AuxConfigJSON: aux,
	})
	if err != nil {
		t.Fatalf("Normalize msgOnly failed: %v", err)
	}
	msgRes := msgOnlyOut.Files["pg/OrderService.proto"]
	if msgRes.IsUServiceSource {
		t.Fatalf("OrderService.proto without uService declaration must have IsUServiceSource=false")
	}
	if !strings.Contains(string(msgRes.CleanContent), `syntax = "proto2";`) {
		t.Fatalf("expected auto syntax=proto2 due to required modifier, got:\n%s", string(msgRes.CleanContent))
	}
}

func TestUServiceConverter_ImplicitImportsDisabledStripPG(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	stripOff := false
	cfg.Global.StripPGSegment = &stripOff
	norm := NewRuleBasedNormalizer(&cfg)

	repo := models.GitRepo{ID: 2, Name: "r", PlatformRepoID: 102, SourceMode: models.GitSourceModePlatformShared}
	raw := "uService DemoSvc {\n  interface Ping(VoidType) return (VoidType);\n}\n"
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo:          repo,
		Files:         map[string][]byte{"pg/DemoSvc.proto": []byte(raw)},
		AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	clean := string(out.Files["pg/DemoSvc.proto"].CleanContent)
	if !strings.Contains(clean, `import "sw/pg/BasicTypeMsg.proto";`) {
		t.Fatalf("when strip_pg_segment=false, implicit VoidType import must stay sw/pg/BasicTypeMsg.proto, got:\n%s", clean)
	}
	if out.Files["pg/DemoSvc.proto"].CleanRelPath != "pg/DemoSvc.proto" {
		t.Fatalf("when strip_pg_segment=false, CleanRelPath must keep pg/, got %q", out.Files["pg/DemoSvc.proto"].CleanRelPath)
	}
}

func TestUServiceConverter_309SampleShapes_AndLineMap(t *testing.T) {
	ctx := context.Background()
	cfg := ProductionUServicePresetConfig()
	norm := NewRuleBasedNormalizer(&cfg)
	repo := models.GitRepo{ID: 99, Name: "corpus-sim", PlatformRepoID: 999, SourceMode: models.GitSourceModePlatformShared}
	aux := BuildEffectiveRepoAuxJSON(repo, &cfg)

	files := make(map[string][]byte, 309)
	for i := 0; i < 309; i++ {
		var body string
		switch i % 5 {
		case 0:
			// Standard uService with inside import + timeout + VoidType
			body = fmt.Sprintf("package svc.p%d;\nuService Svc%d {\n  import \"common/pg/Types%d.proto\";\n  interface Call%d(VoidType) return (Rep%d) (timeout:1000);\n}\n", i, i, i, i, i)
		case 1:
			// Non-*Service filename + multiline interface + single quotes without semicolon
			body = fmt.Sprintf("/* uService Fake {} */\nimport 'sub/pg/Sub%d.proto'\nuService Impl%d\n{\n  interface Run%d(\n    Req%d\n  ) return (\n    Rep%d\n  ) (timeout:2500);\n}\n", i, i, i, i, i)
		case 2:
			// Oneway event + duplicate package
			body = fmt.Sprintf("package dup.p%d;\npackage dup.p%d;\nuService EvtSvc%d {\n  interface OnEvt%d(EvtReq%d) (event);\n  interface OneWay%d(OneReq%d);\n}\n", i, i, i, i, i, i, i)
		case 3:
			// C preprocessor + BOM + CRLF + required field in message alongside uService
			body = fmt.Sprintf("\xEF\xBB\xBF#ifndef H_%d\r\n#define H_%d\r\npackage mix.p%d;\r\nmessage Req%d { required int32 id = 1 [default = 1]; }\r\nuService MixSvc%d {\r\n  interface Do%d(Req%d) return (VoidType);\r\n}\r\n#endif\r\n", i, i, i, i, i, i, i)
		case 4:
			// Weak/public block import + inline block comment
			body = fmt.Sprintf("package pub.p%d;\nuService PubSvc%d {\n  import public \"base/pg/Base%d.proto\";\n  /* inline */ interface Get%d(GetReq%d) return (GetRep%d);\n}\n", i, i, i, i, i, i)
		}
		pathKey := fmt.Sprintf("sub%d/pg/SvcImpl%d.proto", i%10, i)
		if i%20 == 1 {
			pathKey = fmt.Sprintf("sub%d/pg/ReticleStagePhyT%d.proto", i%10, i)
		}
		files[pathKey] = []byte(body)
	}

	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo:          repo,
		Files:         files,
		AuxConfigJSON: aux,
	})
	if err != nil {
		t.Fatalf("Normalize 309 samples failed: %v", err)
	}
	if len(out.Files) != 309 {
		t.Fatalf("expected 309 output files, got %d", len(out.Files))
	}

	passed := 0
	for rp, res := range out.Files {
		if !res.IsUServiceSource {
			t.Fatalf("expected %s IsUServiceSource=true", rp)
		}
		if strings.Contains(res.CleanRelPath, "/pg/") || strings.HasPrefix(res.CleanRelPath, "pg/") {
			t.Fatalf("expected /pg stripped from CleanRelPath, got %q", res.CleanRelPath)
		}
		gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent)
		if !gate.Passed {
			t.Fatalf("sample %s failed ParseProtoSyntaxOnly: %s\nclean:\n%s", rp, gate.ErrorSummary, string(res.CleanContent))
		}
		passed++
	}
	if passed != 309 {
		t.Fatalf("expected 309/309 syntax pass, got %d", passed)
	}
}

func TestUServiceConverter_HoistBareWKTImportAndDedup(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	norm := NewRuleBasedNormalizer(&cfg)
	repo := models.GitRepo{ID: 88, Name: "comf-hpmc", PlatformRepoID: 888, SourceMode: models.GitSourceModePlatformShared}
	raw := `package comf.hpmc;
message Req { optional string id = 1; }
uService HpmcCtrl {
  import "empty.proto";
  interface Notify(Req);
}
`
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo:          repo,
		Files:         map[string][]byte{"hpmc/src/cp/include/pg/HpmcCtrl.proto": []byte(raw)},
		AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	clean := string(out.Files["hpmc/src/cp/include/pg/HpmcCtrl.proto"].CleanContent)
	if strings.Contains(clean, `import "empty.proto";`) {
		t.Fatalf("bare empty.proto must not remain un-canonicalized, got:\n%s", clean)
	}
	if strings.Count(clean, `import "google/protobuf/empty.proto";`) != 1 {
		t.Fatalf("expected exactly 1 canonical google/protobuf/empty.proto import, got:\n%s", clean)
	}
}

func TestUServiceConverter_NoSelfImportWhenFileDefinesImplicitSymbol(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	norm := NewRuleBasedNormalizer(&cfg)
	repo := models.GitRepo{ID: 77, Name: "swp-ltcommon", PlatformRepoID: 777, SourceMode: models.GitSourceModePlatformShared}

	// BasicTypeMsg.proto 自身定义了 VoidType（即使仓内路径不同于 sw/BasicTypeMsg.proto），绝不能给自己注入 import "sw/BasicTypeMsg.proto";
	basicRaw := `syntax = "proto2";
package sw.basic;
message VoidType {
  optional int32 reserved = 1;
}
`
	consumerRaw := `package swp.demo;
uService DemoRpc {
  interface Heartbeat(VoidType) return (VoidType);
}
`
	out, err := norm.Normalize(ctx, NormalizeInput{
		Repo: repo,
		Files: map[string][]byte{
			"platform/ltcommon/pg/BasicTypeMsg.proto": []byte(basicRaw),
			"platform/demo/pg/DemoRpc.proto":          []byte(consumerRaw),
		},
		AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
	})
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	basicClean := string(out.Files["platform/ltcommon/pg/BasicTypeMsg.proto"].CleanContent)
	if strings.Contains(basicClean, "BasicTypeMsg.proto") {
		t.Fatalf("BasicTypeMsg.proto defining VoidType must NOT self-import sw/BasicTypeMsg.proto, got:\n%s", basicClean)
	}
	consumerClean := string(out.Files["platform/demo/pg/DemoRpc.proto"].CleanContent)
	if !strings.Contains(consumerClean, `import "sw/BasicTypeMsg.proto";`) {
		t.Fatalf("consumer DemoRpc.proto must still inject sw/BasicTypeMsg.proto, got:\n%s", consumerClean)
	}
}

func TestUServiceConverter_MultilineBlockComments(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	cfg.Global.DefaultSyntax = "auto"
	norm := NewRuleBasedNormalizer(&cfg)
	repo := models.GitRepo{
		ID:             120,
		Name:           "sync-scphf",
		PlatformRepoID: 1200,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	aux := BuildEffectiveRepoAuxJSON(repo, &cfg)

	t.Run("field_incident_SyncControlPhyFacilityService", func(t *testing.T) {
		raw := `import "sync/scphf/pg/SyncControlPhyFacilityServiceMsg.proto"

uService SyncControlPhyFacilityService {
    interface SCPHFSsa(SCPHFSsaReq) return (SCPHFSsaRep);                                         // SSA动作执行接口
    interface SCPHFQueueSsa (SCPHFQueueSsaReq) return (SCPHFQueueSsaRep) (timeout:5);            // QSSA动作排队接口
    interface SCPHFGetActionResult (SCPHFGetActionResultReq) return (SCPHFGetActionResultRep) (timeout:5);     /* 获取动作结果，用于QSSA动作和
                                                                                               计算型子系统的SCAN动作 */
    interface SCPHFCalcScanTime (SCPHFCalcScanTimeReq) return (SCPHFCalcScanTimeRep) (timeout:5); // 计算扫描时间
    interface SCPHFWaitUntilIdle (SCPHFWaitUntilIdleReq) return (SCPHFWaitUntilIdleRep) (timeout:6);           // 等待子系统状态变为IDLE
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"scphf/pg/SyncControlPhyFacilityService.proto": []byte(raw)},
			AuxConfigJSON: aux,
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		res := out.Files["scphf/pg/SyncControlPhyFacilityService.proto"]
		if !res.IsUServiceSource {
			t.Fatalf("expected IsUServiceSource=true")
		}
		clean := string(res.CleanContent)
		gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent)
		if !gate.Passed {
			t.Fatalf("expected ParseProtoSyntaxOnly to pass, got %s\nclean:\n%s", gate.ErrorSummary, clean)
		}
		for _, expected := range []string{
			`import "sync/scphf/SyncControlPhyFacilityServiceMsg.proto";`,
			`service SyncControlPhyFacilityService {`,
			`rpc SCPHFSsa(SCPHFSsaReq) returns (SCPHFSsaRep);`,
			`rpc SCPHFQueueSsa(SCPHFQueueSsaReq) returns (SCPHFQueueSsaRep); // @uservice: timeout:5`,
			`rpc SCPHFGetActionResult(SCPHFGetActionResultReq) returns (SCPHFGetActionResultRep); // @uservice: timeout:5`,
			`// 计算型子系统的SCAN动作 */`,
			`rpc SCPHFCalcScanTime(SCPHFCalcScanTimeReq) returns (SCPHFCalcScanTimeRep); // @uservice: timeout:5`,
			`rpc SCPHFWaitUntilIdle(SCPHFWaitUntilIdleReq) returns (SCPHFWaitUntilIdleRep); // @uservice: timeout:6`,
		} {
			if !strings.Contains(clean, expected) {
				t.Fatalf("expected %q in clean output:\n%s", expected, clean)
			}
		}

		rawLines := strings.Split(raw, "\n")
		cleanLines := strings.Split(clean, "\n")
		findLine := func(lines []string, substr string) int {
			for idx, l := range lines {
				if strings.Contains(l, substr) {
					return idx + 1
				}
			}
			return 0
		}
		rawGetLine := findLine(rawLines, "interface SCPHFGetActionResult")
		cleanGetLine := findLine(cleanLines, "rpc SCPHFGetActionResult")
		rawCalcLine := findLine(rawLines, "interface SCPHFCalcScanTime")
		cleanCalcLine := findLine(cleanLines, "rpc SCPHFCalcScanTime")
		if rawGetLine == 0 || cleanGetLine == 0 || res.LineMap[cleanGetLine] != rawGetLine {
			t.Fatalf("expected LineMap[%d]==%d for SCPHFGetActionResult, got %d (LineMap=%v)", cleanGetLine, rawGetLine, res.LineMap[cleanGetLine], res.LineMap)
		}
		if rawCalcLine == 0 || cleanCalcLine == 0 || res.LineMap[cleanCalcLine] != rawCalcLine {
			t.Fatalf("expected LineMap[%d]==%d for SCPHFCalcScanTime, got %d (LineMap=%v)", cleanCalcLine, rawCalcLine, res.LineMap[cleanCalcLine], res.LineMap)
		}
	})

	t.Run("interface_trailing_3plus_lines_with_blank", func(t *testing.T) {
		raw := `package demo.v1;
uService LongCommentSvc {
    interface Ping(PingReq) return (PingRep); /* 第一行说明

       第二行空行后的续行
       第三行结尾 */
    interface Pong(PongReq) return (PongRep);
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"demo/pg/LongCommentSvc.proto": []byte(raw)},
			AuxConfigJSON: aux,
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		res := out.Files["demo/pg/LongCommentSvc.proto"]
		clean := string(res.CleanContent)
		if gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent); !gate.Passed {
			t.Fatalf("ParseProtoSyntaxOnly failed: %s\nclean:\n%s", gate.ErrorSummary, clean)
		}
		for _, expected := range []string{
			`rpc Ping(PingReq) returns (PingRep);`,
			`       // 第二行空行后的续行`,
			`       // 第三行结尾 */`,
			`rpc Pong(PongReq) returns (PongRep);`,
		} {
			if !strings.Contains(clean, expected) {
				t.Fatalf("expected %q in clean output:\n%s", expected, clean)
			}
		}
	})

	t.Run("header_import_close_brace_trailing_multiline_blocks", func(t *testing.T) {
		raw := `package demo.v2;
uService BraceSvc { /* 块首注释第一行
    块首注释第二行 */
    import "common/pg/Types.proto"; /* 块内 import 注释第一行
    块内 import 注释第二行 */
    interface Run(RunReq) return (RunRep);
} /* 块尾注释第一行
   块尾注释第二行 */

uService SplitHeaderSvc /* 头注释第一行
   头注释第二行 */
{
    interface Check(CheckReq) return (CheckRep);
} /* 块尾注释紧接 message
   续行结束 */ message AfterMsg { optional int32 id = 1; }
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"demo/pg/BraceSvc.proto": []byte(raw)},
			AuxConfigJSON: aux,
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		res := out.Files["demo/pg/BraceSvc.proto"]
		clean := string(res.CleanContent)
		if gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent); !gate.Passed {
			t.Fatalf("ParseProtoSyntaxOnly failed: %s\nclean:\n%s", gate.ErrorSummary, clean)
		}
		for _, expected := range []string{
			`import "common/Types.proto";`,
			`service BraceSvc {`,
			`rpc Run(RunReq) returns (RunRep);`,
			`service SplitHeaderSvc`,
			`rpc Check(CheckReq) returns (CheckRep);`,
			`message AfterMsg { optional int32 id = 1; }`,
		} {
			if !strings.Contains(clean, expected) {
				t.Fatalf("expected %q in clean output:\n%s", expected, clean)
			}
		}
	})

	t.Run("reverse_and_compound_multiline_blocks", func(t *testing.T) {
		raw := `package demo.v3;
/* 反向注释第一行
   反向注释第二行 */ uService ReverseSvc {
    /* 块内反向第一行
       块内反向第二行 */ import "extra/pg/Dep.proto";
    /* 接口前第一行
       接口前第二行 */ interface Foo(FooReq) return (FooRep);
    /* 复合前第一行
       复合前第二行 */ interface Bar(BarReq) return (BarRep); /* 复合后第一行
       复合后第二行 */
    interface Baz(BazReq) return (BazRep); /* 连续一
       连续一结束 */ /* 连续二
       连续二结束 */
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"demo/pg/ReverseSvc.proto": []byte(raw)},
			AuxConfigJSON: aux,
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		res := out.Files["demo/pg/ReverseSvc.proto"]
		clean := string(res.CleanContent)
		if gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent); !gate.Passed {
			t.Fatalf("ParseProtoSyntaxOnly failed: %s\nclean:\n%s", gate.ErrorSummary, clean)
		}
		for _, expected := range []string{
			`import "extra/Dep.proto";`,
			`service ReverseSvc {`,
			`rpc Foo(FooReq) returns (FooRep);`,
			`rpc Bar(BarReq) returns (BarRep);`,
			`rpc Baz(BazReq) returns (BazRep);`,
		} {
			if !strings.Contains(clean, expected) {
				t.Fatalf("expected %q in clean output:\n%s", expected, clean)
			}
		}
	})

	t.Run("header_block_comment_before_package_syntax_insertion", func(t *testing.T) {
		raw := `/* file header line 1
   file header line 2 */ package demo.v4;
message Msg {
    optional string name = 1;
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"demo/pg/HeaderMsg.proto": []byte(raw)},
			AuxConfigJSON: aux,
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		res := out.Files["demo/pg/HeaderMsg.proto"]
		clean := string(res.CleanContent)
		if gate := ParseProtoSyntaxOnly(res.CleanRelPath, res.CleanContent); !gate.Passed {
			t.Fatalf("ParseProtoSyntaxOnly failed: %s\nclean:\n%s", gate.ErrorSummary, clean)
		}
		if !strings.HasPrefix(clean, `syntax = "proto3";`) {
			t.Fatalf("expected syntax = \"proto3\"; inserted before multiline header block comment, got:\n%s", clean)
		}
	})
}

func TestUServiceConverter_BareEmptyNormalizationAndLocalGuard(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultGovernanceConfig()
	norm := NewRuleBasedNormalizer(&cfg)

	t.Run("normalizes_bare_Empty_in_req_and_rep_and_injects_wkt_import", func(t *testing.T) {
		repo := models.GitRepo{ID: 91, Name: "pomipdc", PlatformRepoID: 911, SourceMode: models.GitSourceModePlatformShared}
		raw := `package MOE;
message InitializeAxisReq { optional int32 axis = 1; }
message StatusRsp { optional int32 code = 1; }
uService MOEIfService {
  interface InitializeAxis(InitializeAxisReq) return (Empty);
  interface Heartbeat() return (StatusRsp);
  interface ResetAll(Empty) return (Empty);
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"po/moe/include/MOEIfService.proto": []byte(raw)},
			AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		clean := string(out.Files["po/moe/include/MOEIfService.proto"].CleanContent)
		for _, want := range []string{
			`import "google/protobuf/empty.proto";`,
			`rpc InitializeAxis(InitializeAxisReq) returns (google.protobuf.Empty);`,
			`rpc Heartbeat(google.protobuf.Empty) returns (StatusRsp);`,
			`rpc ResetAll(google.protobuf.Empty) returns (google.protobuf.Empty);`,
		} {
			if !strings.Contains(clean, want) {
				t.Fatalf("expected %q in clean output, got:\n%s", want, clean)
			}
		}
	})

	t.Run("preserves_bare_Empty_when_file_defines_local_Empty", func(t *testing.T) {
		repo := models.GitRepo{ID: 92, Name: "local-empty", PlatformRepoID: 912, SourceMode: models.GitSourceModePlatformShared}
		raw := `package local.demo;
message Empty {}
message Req { optional int32 id = 1; }
uService LocalSvc {
  interface Ping(Req) return (Empty);
}
`
		out, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          repo,
			Files:         map[string][]byte{"local/demo/LocalSvc.proto": []byte(raw)},
			AuxConfigJSON: BuildEffectiveRepoAuxJSON(repo, &cfg),
		})
		if err != nil {
			t.Fatalf("Normalize failed: %v", err)
		}
		clean := string(out.Files["local/demo/LocalSvc.proto"].CleanContent)
		if !strings.Contains(clean, `rpc Ping(Req) returns (Empty);`) {
			t.Fatalf("expected local Empty preserved, got:\n%s", clean)
		}
		if strings.Contains(clean, `google/protobuf/empty.proto`) || strings.Contains(clean, `google.protobuf.Empty`) {
			t.Fatalf("must not inject google.protobuf.Empty when file defines local Empty, got:\n%s", clean)
		}
	})

	t.Run("end_to_end_reconcile_MOEIfService_with_comf_hpmc_empty_in_pool", func(t *testing.T) {
		moeRepo := models.GitRepo{ID: 93, Name: "pomipdc", PlatformRepoID: 913, SubsystemSlug: "pomipdc", SourceMode: models.GitSourceModePlatformShared}
		hpmcRepo := models.GitRepo{ID: 94, Name: "comf-hpmc", PlatformRepoID: 914, SubsystemSlug: "comf-hpmc", SourceMode: models.GitSourceModePlatformShared}

		moeRaw := `package MOE;
import "empty.proto";
message InitializeAxisReq { optional int32 axis = 1; }
uService MOEIfService {
  interface InitializeAxis(InitializeAxisReq) return (Empty);
}
`
		hpmcEmptyRaw := `syntax = "proto2";
package hpmc;
message Empty {}
`

		moeOut, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          moeRepo,
			Files:         map[string][]byte{"po/moe/include/MOEIfService.proto": []byte(moeRaw)},
			AuxConfigJSON: BuildEffectiveRepoAuxJSON(moeRepo, &cfg),
		})
		if err != nil {
			t.Fatalf("Normalize moe failed: %v", err)
		}
		hpmcOut, err := norm.Normalize(ctx, NormalizeInput{
			Repo:          hpmcRepo,
			Files:         map[string][]byte{"hpmc/src/script/proto2doc-linux/empty.proto": []byte(hpmcEmptyRaw)},
			AuxConfigJSON: BuildEffectiveRepoAuxJSON(hpmcRepo, &cfg),
		})
		if err != nil {
			t.Fatalf("Normalize hpmc empty failed: %v", err)
		}

		moeNF := moeOut.Files["po/moe/include/MOEIfService.proto"]
		moeGate := ParseProtoSyntaxOnly(moeNF.CleanRelPath, moeNF.CleanContent)
		if !moeGate.Passed {
			t.Fatalf("MOE syntax gate failed: %s\n%s", moeGate.ErrorSummary, string(moeNF.CleanContent))
		}
		hpmcNF := hpmcOut.Files["hpmc/src/script/proto2doc-linux/empty.proto"]
		hpmcGate := ParseProtoSyntaxOnly(hpmcNF.CleanRelPath, hpmcNF.CleanContent)
		if !hpmcGate.Passed {
			t.Fatalf("hpmc empty syntax gate failed: %s", hpmcGate.ErrorSummary)
		}

		reconcileOut, err := ReconcilePoolInMemory(ctx, []PoolFileInput{
			{
				ProtoFileID:        1,
				GitRepoID:          moeRepo.ID,
				RepoName:           moeRepo.Name,
				SubsystemSlug:      moeRepo.SubsystemSlug,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "po/moe/include/MOEIfService.proto",
				CleanRelPath:       "po/moe/include/MOEIfService.proto",
				LogicalPath:        "po/moe/include/MOEIfService.proto",
				HasExplicitMapping: true,
				IsUServiceSource:   moeNF.IsUServiceSource,
				PackageName:        moeGate.PackageName,
				Imports:            moeGate.Imports,
				Symbols:            moeGate.Symbols,
				Content:            string(moeNF.CleanContent),
			},
			{
				ProtoFileID:        2,
				GitRepoID:          hpmcRepo.ID,
				RepoName:           hpmcRepo.Name,
				SubsystemSlug:      hpmcRepo.SubsystemSlug,
				Category:           models.ProtoCategoryBusiness,
				RepoFilePath:       "hpmc/src/script/proto2doc-linux/empty.proto",
				CleanRelPath:       "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				LogicalPath:        "comf-hpmc/hpmc/src/script/proto2doc-linux/empty.proto",
				HasExplicitMapping: true,
				PackageName:        hpmcGate.PackageName,
				Imports:            hpmcGate.Imports,
				Symbols:            hpmcGate.Symbols,
				Content:            string(hpmcNF.CleanContent),
			},
		}, PoolReconcileOptions{
			ClosureOnly:        true,
			StripPGSegment:     true,
			EnableR7AutoFix:    true,
			MaxR7Rounds:        10,
			EnableR8Quarantine: true,
			MaxR8Rounds:        10,
		})
		if err != nil {
			t.Fatalf("ReconcilePoolInMemory failed: %v", err)
		}
		if reconcileOut.Report.Stats.CompileErrorCount != 0 || reconcileOut.Report.Stats.QuarantinedCount != 0 {
			t.Fatalf("expected 0 compile errors and 0 quarantined, got stats=%+v quarantined=%+v", reconcileOut.Report.Stats, reconcileOut.Report.Quarantined)
		}
		var moeFinal *PoolFileState
		for _, f := range reconcileOut.Files {
			if f.ProtoFileID == 1 {
				moeFinal = f
				break
			}
		}
		if moeFinal == nil {
			t.Fatalf("missing MOEIfService.proto in output")
		}
		if len(moeFinal.Imports) != 1 || moeFinal.Imports[0] != "google/protobuf/empty.proto" {
			t.Fatalf("expected exactly [google/protobuf/empty.proto] import, got %v\ncontent:\n%s", moeFinal.Imports, moeFinal.Content)
		}
		if strings.Contains(moeFinal.Content, "comf-hpmc") {
			t.Fatalf("MOEIfService.proto must not import comf-hpmc/.../empty.proto, got:\n%s", moeFinal.Content)
		}
	})
}
