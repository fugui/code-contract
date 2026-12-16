package remediation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestVerifyPlansForRepo_PartialFullExpiryAndIsolation(t *testing.T) {
	db := testutil.SetupContractDB(t)

	treeA, err := models.SeedTestProductTree(db, "VER_PROD_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "VER_PROD_B", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}

	pidA, subA := treeA.Product.ID, treeA.Subsystem.ID
	pidB, subB := treeB.Product.ID, treeB.Subsystem.ID
	verA := testutil.EnsureDefaultVersion(t, db, pidA)
	verB := testutil.EnsureDefaultVersion(t, db, pidB)

	tmpDir := t.TempDir()
	cfg := config.Config{
		Storage: config.StorageSection{ProtosDir: tmpDir},
	}

	repoA := models.GitRepo{
		ProductID: &pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlatformRepoID: 4001,
		SubsystemSlug: "sub-a", Name: "svc-a", RepoURL: "https://git.example.internal/a/svc-a.git",
		DefaultBranch: "main", LastSyncCommit: "1111111111111111111111111111111111111111", SyncEnabled: true,
	}
	repoB := models.GitRepo{
		ProductID: &pidB, VersionID: verB.ID, SubsystemElementID: &subB, PlatformRepoID: 4002,
		SubsystemSlug: "sub-b", Name: "svc-b", RepoURL: "https://git.example.internal/b/svc-b.git",
		DefaultBranch: "main", LastSyncCommit: "2222222222222222222222222222222222222222", SyncEnabled: true,
	}
	if err := db.Create(&repoA).Error; err != nil {
		t.Fatalf("创建 repoA 失败: %v", err)
	}
	if err := db.Create(&repoB).Error; err != nil {
		t.Fatalf("创建 repoB 失败: %v", err)
	}
	testutil.BindGovernanceRepo(t, db, repoA, treeA.Module.ID)
	testutil.BindGovernanceRepo(t, db, repoB, treeB.Module.ID)
	bundleA := models.GitProtoBundle{ProductID: pidA, VersionID: verA.ID, GitRepoID: repoA.ID, BundleName: "default", TargetSchemaName: "svc-a"}
	bundleB := models.GitProtoBundle{ProductID: pidB, VersionID: verB.ID, GitRepoID: repoB.ID, BundleName: "default", TargetSchemaName: "svc-b"}
	db.Create(&bundleA)
	db.Create(&bundleB)

	db.Create(&models.ProtoFile{GitRepoID: repoA.ID, BundleID: bundleA.ID, TargetSchemaName: "svc-a", FilePath: "f1.proto", RepoFilePath: "f1.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoA.ID, BundleID: bundleA.ID, TargetSchemaName: "svc-a", FilePath: "f2.proto", RepoFilePath: "f2.proto"})
	db.Create(&models.ProtoFile{GitRepoID: repoB.ID, BundleID: bundleB.ID, TargetSchemaName: "svc-b", FilePath: "fb.proto", RepoFilePath: "fb.proto"})

	rawF1 := "\xEF\xBB\xBFsyntax = \"proto2\";\npackage a.v1;\nmessage M1 { optional int32 id = 1; }\n"
	rawF2 := "package a.v1;\nmessage M2 { optional int32 id = 1; }\n"
	rawFB := "package b.v1;\r\nmessage MB { optional int32 id = 1; }\r\n"

	writeRaw := func(pid uint, sub, repoName, rel, content string) {
		p := filepath.Join(cfg.Storage.GetProductProtosDir(pid), "raw", sub, repoName, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		_ = os.WriteFile(p, []byte(content), 0644)
	}
	writeRaw(pidA, "sub-a", "svc-a", "f1.proto", rawF1)
	writeRaw(pidA, "sub-a", "svc-a", "f2.proto", rawF2)
	writeRaw(pidB, "sub-b", "svc-b", "fb.proto", rawFB)

	ctx := context.Background()
	resA, err := GeneratePlans(ctx, db, GenerateRequest{ProductID: pidA, Config: &cfg, GeneratedBy: "admin"})
	if err != nil || len(resA.Plans) != 1 {
		t.Fatalf("生成 A 计划失败: %v", err)
	}
	resB, err := GeneratePlans(ctx, db, GenerateRequest{ProductID: pidB, Config: &cfg, GeneratedBy: "admin"})
	if err != nil || len(resB.Plans) != 1 {
		t.Fatalf("生成 B 计划失败: %v", err)
	}

	planA := resA.Plans[0]
	planB := resB.Plans[0]

	// 审批并冻结 A 与 B
	for _, pair := range []struct {
		pid uint
		pl  models.RemediationPlan
	}{{pidA, planA}, {pidB, planB}} {
		var items []models.RemediationItem
		db.Where("plan_record_id = ?", pair.pl.ID).Find(&items)
		var decs []DecisionInput
		for _, it := range items {
			decs = append(decs, DecisionInput{ItemID: it.ItemID, Decision: models.RemediationDecisionApproved})
		}
		if _, err := UpdateDecisions(ctx, db, pair.pid, pair.pl.PlanID, "owner", false, decs); err != nil {
			t.Fatalf("审批失败: %v", err)
		}
		if _, _, err := ConfirmPlan(ctx, db, &cfg, pair.pid, pair.pl.PlanID, "owner", 1); err != nil {
			t.Fatalf("冻结失败: %v", err)
		}
	}

	// 场景 1：仅修复 f1.proto（去除 BOM），f2.proto 仍缺失 syntax -> 仅 1 项核销，计划保持 APPROVED
	fixedF1 := "syntax = \"proto2\";\npackage a.v1;\nmessage M1 { optional int32 id = 1; }\n"
	partialRes, err := VerifyPlansForRepo(ctx, db, pidA, repoA.ID, "3333333333333333333333333333333333333333", map[string][]byte{
		"f1.proto": []byte(fixedF1),
		"f2.proto": []byte(rawF2),
	})
	if err != nil {
		t.Fatalf("部分修复复检失败: %v", err)
	}
	if partialRes.VerifiedItemCount != 1 || len(partialRes.VerifiedPlans) != 0 {
		t.Fatalf("预期部分修复核销 1 项且 0 份完成计划，实得: %+v", partialRes)
	}
	var refreshedA models.RemediationPlan
	db.First(&refreshedA, planA.ID)
	if refreshedA.Status != models.RemediationStatusApproved || refreshedA.VerifiedCount != 1 {
		t.Fatalf("预期 planA 保持 APPROVED 且 verified_count=1，实得 status=%s count=%d", refreshedA.Status, refreshedA.VerifiedCount)
	}

	// 场景 2：修复 f2.proto（补齐 syntax = "proto2";）-> 全部批准项达标，计划推进至 VERIFIED；产品 B 不受影响
	fixedF2 := "syntax = \"proto2\";\n\npackage a.v1;\nmessage M2 { optional int32 id = 1; }\n"
	fullRes, err := VerifyPlansForRepo(ctx, db, pidA, repoA.ID, "4444444444444444444444444444444444444444", map[string][]byte{
		"f1.proto": []byte(fixedF1),
		"f2.proto": []byte(fixedF2),
	})
	if err != nil {
		t.Fatalf("全量修复复检失败: %v", err)
	}
	if len(fullRes.VerifiedPlans) != 1 || fullRes.VerifiedPlans[0].PlanID != planA.PlanID {
		t.Fatalf("预期 planA 推进至 VERIFIED，实得: %+v", fullRes.VerifiedPlans)
	}
	db.First(&refreshedA, planA.ID)
	if refreshedA.Status != models.RemediationStatusVerified || refreshedA.VerifiedCount != 2 {
		t.Fatalf("预期 planA=VERIFIED count=2，实得 status=%s count=%d", refreshedA.Status, refreshedA.VerifiedCount)
	}
	var refreshedB models.RemediationPlan
	db.First(&refreshedB, planB.ID)
	if refreshedB.Status != models.RemediationStatusApproved {
		t.Fatalf("产品 A 同步不得影响产品 B 计划状态，实得 %s", refreshedB.Status)
	}

	// 场景 3：过期计划在同步复检时自动流转 EXPIRED
	db.Model(&models.RemediationPlan{}).Where("id = ?", planB.ID).Update("expires_at", time.Now().UTC().Add(-time.Hour))
	expRes, err := VerifyPlansForRepo(ctx, db, pidB, repoB.ID, "5555555555555555555555555555555555555555", map[string][]byte{
		"fb.proto": []byte(rawFB),
	})
	if err != nil {
		t.Fatalf("过期复检失败: %v", err)
	}
	if len(expRes.ExpiredPlanIDs) != 1 || expRes.ExpiredPlanIDs[0] != planB.PlanID {
		t.Fatalf("预期 planB 标记过期，实得: %+v", expRes.ExpiredPlanIDs)
	}
	db.First(&refreshedB, planB.ID)
	if refreshedB.Status != models.RemediationStatusExpired {
		t.Fatalf("预期 planB 状态为 EXPIRED，实得 %s", refreshedB.Status)
	}
}
