package topology

import (
	"context"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestProtoOwnership_AppendixASQL1To5_Baseline_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "SQL_BASE_PROD", NameCn: "基线产品", NameEn: "SQL_BASE_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "SQL_BASE_SUB", "基线子系统", nil, nil)

	repoModID := uint(8201)
	repoSubOnlyID := uint(8202)
	mod := models.PlatformArchElement{
		Identifier: "MOD_PAY", NameCn: "支付模块", NameEn: "MOD_PAY",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoModID, Subdirectory: "services/pay",
	}
	mustCreate(t, db, &mod)

	pidCopy := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pidCopy)
	subIDCopy := sub.ID
	r1 := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &subIDCopy,
		Name: "pay-repo", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/pay.git", PlatformRepoID: uint64(repoModID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	r2 := models.GitRepo{
		ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &subIDCopy,
		Name: "legacy-sub-only", Provider: models.GitProviderGitLab,
		RepoURL: "https://git.example.com/legacy-sub.git", PlatformRepoID: uint64(repoSubOnlyID),
		SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true,
	}
	mustCreate(t, db, &r1)
	mustCreate(t, db, &r2)

	b1 := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: r1.ID, BundleName: "pay", TargetSchemaName: "pay-schema"}
	b2 := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: r2.ID, BundleName: "legacy", TargetSchemaName: "legacy-schema"}
	mustCreate(t, db, &b1)
	mustCreate(t, db, &b2)

	// 写入 ProtoFile（含模块命中、子系统回退、跨仓双供给、手工锁定）
	pf1 := models.ProtoFile{
		GitRepoID: r1.ID, BundleID: b1.ID, TargetSchemaName: b1.TargetSchemaName,
		FilePath: "pay/v1/pay.proto", RepoFilePath: "services/pay/pg/v1/pay.proto",
		CleanRelPath: "pay/v1/pay.proto", ContentSHA256: "sha-pay-1",
	}
	pf2 := models.ProtoFile{
		GitRepoID: r2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "legacy/foo.proto", RepoFilePath: "proto/legacy/foo.proto",
		CleanRelPath: "legacy/foo.proto", ContentSHA256: "sha-foo-1",
	}
	pf3DupCopy := models.ProtoFile{
		GitRepoID: r2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "pay/v1/pay.proto", RepoFilePath: "proto/pay/v1/pay.proto",
		CleanRelPath: "pay/v1/pay.proto", ContentSHA256: "sha-pay-1", IsExternalCopy: true,
	}
	manualModID := mod.ID
	pfManual := models.ProtoFile{
		GitRepoID: r2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "manual/keep.proto", RepoFilePath: "proto/manual/keep.proto",
		CleanRelPath: "manual/keep.proto", ContentSHA256: "sha-keep",
		OwnerManualOverride: true, OwnerElementID: &manualModID,
		OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
	}
	mustCreate(t, db, &pf1)
	mustCreate(t, db, &pf2)
	mustCreate(t, db, &pf3DupCopy)
	mustCreate(t, db, &pfManual)

	// 激活 Schema + ProtoOperation 用于 SQL-4
	schema := models.ProtoSchema{
		ProductID: prod.ID, VersionID: verPool.ID, Name: b1.TargetSchemaName, Version: 1,
		FileName: "pay.pb", FileSHA256: "pb-sha-1", FileSize: 1024,
		DescriptorBytes: []byte{0x08, 0x01}, IsActive: true,
		GitRepoID: &r1.ID, SourceBundleID: &b1.ID, SourceType: models.ProtoSourceGitPipeline,
	}
	mustCreate(t, db, &schema)
	mustCreate(t, db, &models.ProtoOperation{
		ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID,
		ServiceName: "pay.v1.PayService", ProtoPackage: "pay.v1", ProtoService: "PayService",
		Operation: "CreateOrder", ProtoFile: "pay/v1/pay.proto", IsActive: true,
	})
	mustCreate(t, db, &models.ModuleService{
		ProductID: prod.ID, ModuleElementID: &manualModID,
		ServiceName: "PayService-Main", ProtoServiceName: "pay.v1.PayService",
		ProtoMatchConfidence: models.ProtoMatchConfExact, Source: models.ServiceSourceCSGDiscovered,
	})

	// 第一次执行物化
	if _, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID}); err != nil {
		t.Fatalf("first ReconcileProtoFileOwnership failed: %v", err)
	}

	// SQL-1: 9 态分布与 PENDING == 0
	var pendingCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM contract_proto_files WHERE is_deleted = false AND owner_match_status = 'PENDING'`).Scan(&pendingCount).Error; err != nil || pendingCount != 0 {
		t.Fatalf("SQL-1 expected 0 PENDING, got %d (err=%v)", pendingCount, err)
	}
	var fbInvalid int64
	if err := db.Raw(`SELECT COUNT(*) FROM contract_proto_files WHERE is_deleted = false AND owner_match_status = 'MATCHED_SUBSYSTEM_FALLBACK' AND (owner_element_id IS NOT NULL OR owner_subsystem_element_id IS NULL)`).Scan(&fbInvalid).Error; err != nil || fbInvalid != 0 {
		t.Fatalf("SQL-1 MATCHED_SUBSYSTEM_FALLBACK invariant violated: %d (err=%v)", fbInvalid, err)
	}

	// SQL-2: 缺口清单
	type sql2Row struct {
		SubsystemCode      string
		PlatformRepoID     uint64
		OwnerGapReason     string
		AffectedProtoFiles int64
	}
	var sql2 []sql2Row
	err := db.Raw(`
		SELECT COALESCE(sub.identifier, 'UNBOUND_SUBSYSTEM') AS subsystem_code,
		       gr.platform_repo_id, pf.owner_gap_reason, COUNT(*) AS affected_proto_files
		FROM contract_proto_files pf
		JOIN contract_git_repos gr ON gr.id = pf.git_repo_id
		LEFT JOIN architecture_elements sub ON sub.id = pf.owner_subsystem_element_id
		WHERE pf.is_deleted = false AND pf.owner_gap_reason <> ''
		GROUP BY sub.identifier, gr.platform_repo_id, pf.owner_gap_reason
		ORDER BY affected_proto_files DESC`).Scan(&sql2).Error
	if err != nil || len(sql2) == 0 || sql2[0].SubsystemCode != "SQL_BASE_SUB" {
		t.Fatalf("SQL-2 unexpected result: %+v (err=%v)", sql2, err)
	}

	// SQL-3: 未豁免多仓重复供给计数
	type sql3Row struct {
		LogicalPath      string
		RepoCount        int64
		ContentIdentical bool
	}
	var sql3 []sql3Row
	err = db.Raw(`
		SELECT COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path) AS logical_path,
		       COUNT(DISTINCT pf.git_repo_id) AS repo_count,
		       CASE WHEN COUNT(DISTINCT pf.content_sha256) = 1 THEN true ELSE false END AS content_identical
		FROM contract_proto_files pf
		JOIN contract_git_repos gr ON gr.id = pf.git_repo_id
		LEFT JOIN contract_proto_import_owners pio
		  ON pio.product_id = COALESCE(gr.product_id, 0)
		 AND pio.logical_path = COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path)
		 AND pio.source = 'MANUAL'
		WHERE pf.is_deleted = false
		  AND pf.owner_match_status <> 'EXEMPT_SHARED_BASE'
		  AND pio.id IS NULL
		GROUP BY COALESCE(NULLIF(pf.clean_rel_path, ''), pf.file_path)
		HAVING COUNT(DISTINCT pf.git_repo_id) > 1`).Scan(&sql3).Error
	if err != nil || len(sql3) != 1 || sql3[0].LogicalPath != "pay/v1/pay.proto" || !sql3[0].ContentIdentical {
		t.Fatalf("SQL-3 unexpected result: %+v (err=%v)", sql3, err)
	}

	// SQL-4: 设计期服务 vs 运行期台账覆盖比
	type sql4Row struct {
		ProductID                   uint
		DesignServiceCount          int64
		DesignModuleOwnedCount      int64
		DesignSubsystemCoveredCount int64
		TotalRuntimeServices        int64
		ClaimedRuntimeServices      int64
		ExactClaimedServices        int64
	}
	var sql4 []sql4Row
	err = db.Raw(`
		WITH active_proto_services AS (
		  SELECT DISTINCT ps.product_id, po.service_name,
		    MAX(CASE WHEN pf.owner_element_id IS NOT NULL THEN 1 ELSE 0 END) AS has_module_owner,
		    MAX(CASE WHEN pf.owner_subsystem_element_id IS NOT NULL THEN 1 ELSE 0 END) AS has_subsystem_owner
		  FROM contract_proto_operations po
		  JOIN contract_proto_schemas ps ON ps.id = po.schema_id AND ps.is_active = true
		  LEFT JOIN contract_proto_files pf
		    ON pf.git_repo_id = ps.git_repo_id AND pf.is_deleted = false
		   AND (pf.file_path = po.proto_file OR pf.clean_rel_path = po.proto_file OR pf.repo_file_path = po.proto_file)
		  WHERE po.is_active = true
		  GROUP BY ps.product_id, po.service_name
		),
		runtime_ledger AS (
		  SELECT product_id,
		    COUNT(*) AS total_runtime_services,
		    COUNT(*) FILTER (WHERE module_element_id IS NOT NULL) AS claimed_runtime_services,
		    COUNT(*) FILTER (WHERE module_element_id IS NOT NULL AND proto_match_confidence = 'EXACT') AS exact_claimed_services
		  FROM contract_module_services GROUP BY product_id
		)
		SELECT aps.product_id, COUNT(*) AS design_service_count,
		  COUNT(*) FILTER (WHERE aps.has_module_owner = 1) AS design_module_owned_count,
		  COUNT(*) FILTER (WHERE aps.has_subsystem_owner = 1) AS design_subsystem_covered_count,
		  COALESCE(rl.total_runtime_services, 0) AS total_runtime_services,
		  COALESCE(rl.claimed_runtime_services, 0) AS claimed_runtime_services,
		  COALESCE(rl.exact_claimed_services, 0) AS exact_claimed_services
		FROM active_proto_services aps
		LEFT JOIN runtime_ledger rl ON rl.product_id = aps.product_id
		GROUP BY aps.product_id, rl.total_runtime_services, rl.claimed_runtime_services, rl.exact_claimed_services`).Scan(&sql4).Error
	if err != nil || len(sql4) != 1 || sql4[0].DesignServiceCount != 1 || sql4[0].DesignModuleOwnedCount != 1 || sql4[0].ExactClaimedServices != 1 {
		t.Fatalf("SQL-4 unexpected result: %+v (err=%v)", sql4, err)
	}

	// SQL-5: 连续两次重算 Diff == 0 且 owner_manual_override 零覆写
	if err := db.Exec(`DROP TABLE IF EXISTS tmp_own_snap_1`).Error; err != nil {
		t.Fatalf("drop tmp_own_snap_1 failed: %v", err)
	}
	if err := db.Exec(`CREATE TEMP TABLE tmp_own_snap_1 AS SELECT id, owner_element_id, owner_subsystem_element_id, owner_match_status, owner_gap_reason, owner_manual_override FROM contract_proto_files`).Error; err != nil {
		t.Fatalf("create tmp_own_snap_1 failed: %v", err)
	}
	if _, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID}); err != nil {
		t.Fatalf("second ReconcileProtoFileOwnership failed: %v", err)
	}
	var diffRows int64
	err = db.Raw(`
		SELECT COUNT(*) AS diff_rows
		FROM contract_proto_files cur
		JOIN tmp_own_snap_1 prev ON prev.id = cur.id
		WHERE cur.owner_element_id IS DISTINCT FROM prev.owner_element_id
		   OR cur.owner_subsystem_element_id IS DISTINCT FROM prev.owner_subsystem_element_id
		   OR cur.owner_match_status IS DISTINCT FROM prev.owner_match_status
		   OR cur.owner_gap_reason IS DISTINCT FROM prev.owner_gap_reason`).Scan(&diffRows).Error
	if err != nil || diffRows != 0 {
		t.Fatalf("SQL-5 expected 0 diff_rows on idempotent rerun, got %d (err=%v)", diffRows, err)
	}
	var gotManual models.ProtoFile
	if err := db.First(&gotManual, pfManual.ID).Error; err != nil || !gotManual.OwnerManualOverride || gotManual.OwnerElementID == nil || *gotManual.OwnerElementID != mod.ID {
		t.Fatalf("SQL-5 manual override corrupted: %+v (err=%v)", gotManual, err)
	}
	_ = datatypes.JSON(nil)
}
