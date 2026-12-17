package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/protodoc"
	"code-contract/internal/testutil"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestProtoFiles_ReadOnlyVersionsDiff_ZeroLockColumns(t *testing.T) {
	t.Setenv("CONTRACT_CRYPTO_KEY", "test-contract-crypto-key-m25-32bytes!")
	r, db := setupProtoDocRouterAndDB(t)

	if err := models.EnsureBuiltinCheckRules(db); err != nil {
		t.Fatalf("EnsureBuiltinCheckRules 失败: %v", err)
	}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "setting_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"setting_val"}),
	}).Create(&models.ModuleSetting{
		SettingKey: "outbound_trusted_cidrs",
		SettingVal: "127.0.0.0/8",
	}).Error; err != nil {
		t.Fatalf("写入 outbound_trusted_cidrs 失败: %v", err)
	}

	// 1. 强校验 contract_proto_files 绝对禁止存在任何写锁/悲观锁字段
	colTypes, err := db.Migrator().ColumnTypes(&models.ProtoFile{})
	if err != nil {
		t.Fatalf("获取 contract_proto_files 列信息失败: %v", err)
	}
	for _, ct := range colTypes {
		name := strings.ToLower(ct.Name())
		if strings.Contains(name, "lock") {
			t.Fatalf("contract_proto_files 严禁存在悲观锁列，发现禁止列: %s", name)
		}
	}

	// 2. 启动 Mock GitLab Server 并通过 SyncService 执行两轮 Commit 同步（覆盖多版本、软删除、静态违规、符号锚点）
	mockGit := newHandlerMockGitLab("glpat-pfile-token")
	mockGit.setBranch("main", &handlerMockCommit{
		SHA:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Message: "feat: initial order v1",
		Author:  "Bob",
		Email:   "bob@example.com",
		Files: map[string]string{
			"order/order.proto": `syntax = "proto3";
package dophi.order.v1;

// 创建请求
message CreateOrderReq {
  string order_no = 1;
}

// 创建响应
message CreateOrderRsp {
  int32 code = 1;
}

// 订单服务
service OrderService {
  // 创建订单
  rpc CreateOrder (CreateOrderReq) returns (CreateOrderRsp);
}
`,
			"order/legacy.proto": `syntax = "proto3";
package dophi.order.v1;

// 即将废弃的消息
message LegacyInfo {
  string tag = 1;
}
`,
		},
	})
	gitSrv := httptest.NewServer(mockGit)
	defer gitSrv.Close()

	tree, ver := testutil.SeedDefaultPool(t, db, "PFILE")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)
	repo := &models.GitRepo{
		ProductID:      &pid,
		VersionID:      ver.ID,
		SyncEnabled:    true,
		Name:           "pfile-test-repo",
		Provider:       models.GitProviderGitLab,
		RepoURL:        gitSrv.URL + "/dophi/order.git",
		APIBaseURL:     gitSrv.URL,
		DefaultBranch:  "main",
		AuthType:       models.GitAuthToken,
		AutoCompile:    false,
		AutoActivate:   false,
		LintOnSync:     true,
		PlatformRepoID: 1,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	if err := repo.SetCredentials("glpat-pfile-token"); err != nil {
		t.Fatalf("SetCredentials 失败: %v", err)
	}
	if err := db.Create(repo).Error; err != nil {
		t.Fatalf("创建 GitRepo 失败: %v", err)
	}
	if err := db.Model(repo).Update("auto_compile", false).Error; err != nil {
		t.Fatalf("关闭 repo auto_compile 失败: %v", err)
	}
	testutil.BindGovernanceRepo(t, db, *repo, tree.Module.ID)
	bundle := &models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repo.ID,
		BundleName:       "order-bundle",
		TargetSchemaName: "order-git-schema",
		Category:         models.ProtoCategoryBusiness,
		SubdirPath:       "order",
		IncludeDirsJSON:  datatypes.JSON([]byte(`["."]`)),
		FileGlobsJSON:    datatypes.JSON([]byte(`["*.proto"]`)),
		AutoCompile:      false, // 首轮仅落库文件版本，次轮开启编译避免同池同名 Schema 重复创建
		AutoActivate:     false,
		LintOnSync:       true,
	}
	if err := db.Create(bundle).Error; err != nil {
		t.Fatalf("创建 GitProtoBundle 失败: %v", err)
	}
	if err := db.Model(bundle).Updates(map[string]any{"auto_compile": false, "auto_activate": false}).Error; err != nil {
		t.Fatalf("关闭 bundle auto_compile 失败: %v", err)
	}

	decReg, decErr := handlers.GetDecoderRegistry()
	if decErr != nil {
		t.Fatalf("GetDecoderRegistry 失败: %v", decErr)
	}
	if err := models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		syncSvc := gitclient.NewSyncService(tx, scopedReg, nil)
		_, sErr := syncSvc.SyncRepo(context.Background(), repo.ID, gitclient.SyncOptions{Branch: "main"})
		return sErr
	}); err != nil {
		t.Fatalf("第 1 轮 SyncRepo 失败: %v", err)
	}

	// Commit 2：开启 AutoCompile 移除废弃 legacy.proto（验证软删除）并新增未写注释的 CancelOrder
	if err := db.Model(repo).Update("auto_compile", true).Error; err != nil {
		t.Fatalf("更新 repo auto_compile 失败: %v", err)
	}
	if err := db.Model(bundle).Updates(map[string]any{"auto_compile": true, "auto_activate": true}).Error; err != nil {
		t.Fatalf("更新 bundle 配置失败: %v", err)
	}
	mockGit.setBranch("main", &handlerMockCommit{
		SHA:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Message: "feat: add CancelOrder & remove legacy.proto",
		Author:  "Carol",
		Email:   "carol@example.com",
		Files: map[string]string{
			"order/order.proto": `syntax = "proto3";
package dophi.order.v1;

// 创建请求
message CreateOrderReq {
  string order_no = 1;
}

// 创建响应
message CreateOrderRsp {
  int32 code = 1;
}

// 订单服务
service OrderService {
  // 创建订单
  rpc CreateOrder (CreateOrderReq) returns (CreateOrderRsp);
  rpc CancelOrder (CreateOrderReq) returns (CreateOrderRsp);
}
`,
		},
	})
	if err := models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		syncSvc := gitclient.NewSyncService(tx, scopedReg, nil)
		if _, sErr := syncSvc.SyncRepo(context.Background(), repo.ID, gitclient.SyncOptions{Branch: "main", ForceCompile: true}); sErr != nil {
			return sErr
		}
		var previewSchema models.ProtoSchema
		if err := tx.Where("name = ?", bundle.TargetSchemaName).Order("version DESC, id DESC").First(&previewSchema).Error; err != nil {
			return err
		}
		_, actSchema, _, aErr := scopedReg.ActivateSchemaVersion(previewSchema.ID, decoder.BatchActivateOptions{
			AllowBreaking:  true,
			BreakingReason: "测试验证 Commit 2 同步后发布激活与活体文档源码锚点",
		})
		if aErr != nil {
			return aErr
		}
		_, _ = protodoc.RebuildForSchema(tx, actSchema)
		return nil
	}); err != nil {
		t.Fatalf("第 2 轮 SyncRepo 与激活失败: %v", err)
	}
	_ = decReg.ReloadProduct(pid)

	viewer := createTestUserInDB(t, db, "pfile_viewer", "viewer")
	jwtToken := generateTestJWT(t, viewer)

	// 3. 查询 GET /api/proto-files：默认排除 is_deleted=true，含分页，不含 lock 字段
	var orderFileID uint64
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files?git_repo_id="+strconv.FormatUint(repo.ID, 10)+"&page=1&page_size=25", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/proto-files 期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
		raw := w.Body.String()
		if strings.Contains(raw, `"locked"`) || strings.Contains(raw, `"locked_by"`) {
			t.Fatalf("GET /api/proto-files 禁止返回锁字段: %s", raw)
		}
		var listResp struct {
			Items []struct {
				ID               uint64  `json:"id"`
				GitRepoID        *uint64 `json:"git_repo_id"`
				BundleID         *uint64 `json:"bundle_id"`
				FilePath         string  `json:"file_path"`
				LatestVersion    int     `json:"latest_version"`
				LatestCommitSHA  string  `json:"latest_commit_sha"`
				TargetSchemaName string  `json:"target_schema_name"`
				IsDeleted        bool    `json:"is_deleted"`
			} `json:"items"`
			Total    int `json:"total"`
			PageSize int `json:"page_size"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("解析文件列表失败: %v", err)
		}
		if listResp.Total != 1 || len(listResp.Items) != 1 || listResp.PageSize != 25 {
			t.Fatalf("默认应仅返回 1 个未软删文件且 page_size=25，实际: %+v", listResp)
		}
		if listResp.Items[0].FilePath != "order.proto" || listResp.Items[0].LatestVersion != 2 ||
			listResp.Items[0].LatestCommitSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ||
			listResp.Items[0].GitRepoID == nil || *listResp.Items[0].GitRepoID != repo.ID {
			t.Fatalf("文件 DTO 元数据不符: %+v", listResp.Items[0])
		}
		orderFileID = listResp.Items[0].ID
	}

	// 验证非法 page_size=10 降级为 25 且 include_deleted=true 返回 2 条
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files?git_repo_id="+strconv.FormatUint(repo.ID, 10)+"&include_deleted=true&page_size=10", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("include_deleted=true 期望 200，实际 %d", w.Code)
		}
		var listResp struct {
			Total    int `json:"total"`
			PageSize int `json:"page_size"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &listResp)
		if listResp.Total != 2 || listResp.PageSize != 25 {
			t.Fatalf("期望 include_deleted=true 返回 2 条且非法 page_size 回退为 25，实际: %+v", listResp)
		}
	}

	// 4. GET /api/proto-files/:id/content 验证最新正文、Violation 叠加、SymbolAnchor 精确行号
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files/"+strconv.FormatUint(orderFileID, 10)+"/content", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /content 期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
		var contentResp struct {
			File struct {
				ID uint64 `json:"id"`
			} `json:"file"`
			Version struct {
				Version   int    `json:"version"`
				CommitSHA string `json:"commit_sha"`
				Author    string `json:"author_name"`
			} `json:"version"`
			Content       string                  `json:"content"`
			Violations    []models.CheckViolation `json:"violations"`
			SymbolAnchors []struct {
				SymbolKind     string `json:"symbol_kind"`
				SymbolFullName string `json:"symbol_full_name"`
				StartLine      int    `json:"start_line"`
			} `json:"symbol_anchors"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &contentResp); err != nil {
			t.Fatalf("解析 /content 失败: %v", err)
		}
		if contentResp.Version.Version != 2 || contentResp.Version.Author != "Carol" ||
			!strings.Contains(contentResp.Content, "CancelOrder") {
			t.Fatalf("最新版内容或提交作者异常: %+v", contentResp.Version)
		}
		if len(contentResp.Violations) == 0 {
			t.Fatalf("期望 CancelOrder 触发的 CheckViolation 叠加返回，实际为空")
		}
		if len(contentResp.SymbolAnchors) == 0 {
			t.Fatalf("期望返回 symbol_anchors 供 #L 行号锚点跳转，实际为空")
		}
	}

	// 5. GET /api/proto-files/:id/versions 仅保留当前生效修订（单行模型），不含大文本 content
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files/"+strconv.FormatUint(orderFileID, 10)+"/versions", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /versions 期望 200，实际 %d", w.Code)
		}
		if strings.Contains(w.Body.String(), `"content"`) || strings.Contains(w.Body.String(), "CreateOrderReq") {
			t.Fatalf("/versions 列表绝对不能返回大文本正文: %s", w.Body.String())
		}
		var verResp struct {
			Items []struct {
				Version   int    `json:"version"`
				CommitSHA string `json:"commit_sha"`
				Author    string `json:"author_name"`
			} `json:"items"`
			Total int `json:"total"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &verResp)
		if verResp.Total != 1 || len(verResp.Items) != 1 || verResp.Items[0].Version != 2 {
			t.Fatalf("终态单行模型期望返回 1 条 version=2 记录，实际: %+v", verResp)
		}
	}

	// 6. GET /api/proto-files/:id/diff 已随历史修订下线返回 410 Gone
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-files/"+strconv.FormatUint(orderFileID, 10)+"/diff?from_version=prev&to_version=latest", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "CONTRACT_HISTORY_REMOVED") {
			t.Fatalf("已退役的 GET /diff 期望 410 CONTRACT_HISTORY_REMOVED，实际 %d: %s", w.Code, w.Body.String())
		}
	}

	// 7. M23 活体文档详情需关联真实 source_file_id，支持 ?tab=sources&file_id=<id>#L<line> 无损跳链
	{
		req := httptest.NewRequest(http.MethodGet, "/api/proto-docs/services/dophi.order.v1.OrderService", nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/proto-docs/services/... 期望 200，实际 %d: %s", w.Code, w.Body.String())
		}
		var svcDoc struct {
			SourceFileID *uint64 `json:"source_file_id"`
			StartLine    int     `json:"start_line"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &svcDoc)
		if svcDoc.SourceFileID == nil || *svcDoc.SourceFileID != orderFileID || svcDoc.StartLine <= 0 {
			t.Fatalf("文档详情应当返回精确的 source_file_id=%d 与 start_line>0，实际: %+v", orderFileID, svcDoc)
		}
	}
}

func TestListProtoFiles_QuarantineFiltersAndReasonZH(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	tree, ver := testutil.SeedDefaultPool(t, db, "QFILT")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	repoA := &models.GitRepo{
		ProductID:      &pid,
		VersionID:      ver.ID,
		SyncEnabled:    true,
		Name:           "alpha-quar-repo",
		Provider:       models.GitProviderGitLab,
		RepoURL:        "https://git.example.com/alpha.git",
		APIBaseURL:     "https://git.example.com",
		DefaultBranch:  "main",
		AuthType:       models.GitAuthNone,
		PlatformRepoID: 101,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	repoB := &models.GitRepo{
		ProductID:      &pid,
		VersionID:      ver.ID,
		SyncEnabled:    true,
		Name:           "beta-quar-repo",
		Provider:       models.GitProviderGitLab,
		RepoURL:        "https://git.example.com/beta.git",
		APIBaseURL:     "https://git.example.com",
		DefaultBranch:  "main",
		AuthType:       models.GitAuthNone,
		PlatformRepoID: 102,
		SourceMode:     models.GitSourceModePlatformShared,
	}
	if err := db.Create(repoA).Error; err != nil {
		t.Fatalf("创建 repoA 失败: %v", err)
	}
	if err := db.Create(repoB).Error; err != nil {
		t.Fatalf("创建 repoB 失败: %v", err)
	}
	testutil.BindGovernanceRepo(t, db, *repoA, tree.Module.ID)
	testutil.BindGovernanceRepo(t, db, *repoB, tree.Module.ID)

	bundleA := &models.GitProtoBundle{ProductID: pid, VersionID: ver.ID, GitRepoID: repoA.ID, BundleName: "alpha-b", TargetSchemaName: "alpha-schema"}
	bundleB := &models.GitProtoBundle{ProductID: pid, VersionID: ver.ID, GitRepoID: repoB.ID, BundleName: "beta-b", TargetSchemaName: "beta-schema"}
	if err := db.Create(bundleA).Error; err != nil {
		t.Fatalf("创建 bundleA 失败: %v", err)
	}
	if err := db.Create(bundleB).Error; err != nil {
		t.Fatalf("创建 bundleB 失败: %v", err)
	}

	files := []models.ProtoFile{
		{
			GitRepoID:        repoA.ID,
			BundleID:         bundleA.ID,
			TargetSchemaName: "alpha-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "ok.proto",
			RepoFilePath:     "proto/ok.proto",
			PackageName:      "alpha.v1",
			PipelineStatus:   models.ProtoPipelineNormalized,
			QuarantineStage:  models.ProtoQuarantineStageNone,
		},
		{
			GitRepoID:        repoA.ID,
			BundleID:         bundleA.ID,
			TargetSchemaName: "alpha-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "lfs.proto",
			RepoFilePath:     "proto/lfs.proto",
			PackageName:      "alpha.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageCollect,
			StatusReason:     "LFS_POINTER: git-lfs pointer",
		},
		{
			GitRepoID:        repoA.ID,
			BundleID:         bundleA.ID,
			TargetSchemaName: "alpha-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "bad_syntax.proto",
			RepoFilePath:     "proto/bad_syntax.proto",
			PackageName:      "alpha.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageNormalize,
			StatusReason:     "PARSE_FAILED: L3:1 syntax error: unexpected EOF",
		},
		{
			GitRepoID:        repoB.ID,
			BundleID:         bundleB.ID,
			TargetSchemaName: "beta-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "missing_dep.proto",
			RepoFilePath:     "proto/missing_dep.proto",
			PackageName:      "beta.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageReconcileR8,
			StatusReason:     "genuinely-missing: dep/foo.proto",
		},
	}
	if err := db.Create(&files).Error; err != nil {
		t.Fatalf("写入 ProtoFile 失败: %v", err)
	}

	// 插入一条未关联 Git 的虚拟描述集记录，确保按 pipeline_status / quarantine_stage 过滤时不会回退混入
	virtualSchema := &models.ProtoSchema{
		ProductID:       pid,
		VersionID:       ver.ID,
		Name:            "virtual-only-schema",
		Version:         1,
		SourceType:      models.ProtoSourceUploadPB,
		FileName:        "virtual.pb",
		FileSHA256:      "deadbeef",
		FileSize:        5,
		DescriptorBytes: []byte("dummy"),
		IsActive:        true,
	}
	if err := db.Create(virtualSchema).Error; err != nil {
		t.Fatalf("创建 virtualSchema 失败: %v", err)
	}

	viewer := createTestUserInDB(t, db, "qfilt_viewer", "viewer")
	jwtToken := generateTestJWT(t, viewer)

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	type listPayload struct {
		Items []struct {
			ID              uint64 `json:"id"`
			GitRepoName     string `json:"git_repo_name"`
			FilePath        string `json:"file_path"`
			PipelineStatus  string `json:"pipeline_status"`
			QuarantineStage string `json:"quarantine_stage"`
			StatusReason    string `json:"status_reason"`
			StatusReasonZH  string `json:"status_reason_zh"`
		} `json:"items"`
		Total int `json:"total"`
	}

	// 1. pipeline_status=QUARANTINED 仅返回 3 条隔离文件并包含中文原因与隔离阶段
	wAll := doGet("/api/proto-files?pipeline_status=QUARANTINED")
	if wAll.Code != http.StatusOK {
		t.Fatalf("QUARANTINED 查询期望 200，实际 %d: %s", wAll.Code, wAll.Body.String())
	}
	var allResp listPayload
	if err := json.Unmarshal(wAll.Body.Bytes(), &allResp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if allResp.Total != 3 || len(allResp.Items) != 3 {
		t.Fatalf("QUARANTINED 期望返回 3 条，实际: %+v", allResp)
	}
	for _, it := range allResp.Items {
		if it.PipelineStatus != models.ProtoPipelineQuarantined || it.QuarantineStage == "" || it.StatusReasonZH == "" {
			t.Fatalf("隔离文件 DTO 缺少 quarantine_stage 或 status_reason_zh: %+v", it)
		}
	}

	// 2. quarantine_stage=NORMALIZE 精确过滤
	wNorm := doGet("/api/proto-files?pipeline_status=QUARANTINED&quarantine_stage=NORMALIZE")
	if wNorm.Code != http.StatusOK {
		t.Fatalf("NORMALIZE 查询期望 200，实际 %d: %s", wNorm.Code, wNorm.Body.String())
	}
	var normResp listPayload
	_ = json.Unmarshal(wNorm.Body.Bytes(), &normResp)
	if normResp.Total != 1 || normResp.Items[0].FilePath != "bad_syntax.proto" ||
		!strings.Contains(normResp.Items[0].StatusReasonZH, "语法解析失败") {
		t.Fatalf("NORMALIZE 过滤结果不符合预期: %+v", normResp)
	}

	// 3. 非法 quarantine_stage 返回 400
	wBad := doGet("/api/proto-files?quarantine_stage=BAD")
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("非法 quarantine_stage 期望 400，实际 %d: %s", wBad.Code, wBad.Body.String())
	}

	// 4. search 支持仓库名与 status_reason 检索
	wRepoSearch := doGet("/api/proto-files?pipeline_status=QUARANTINED&search=beta-quar-repo")
	if wRepoSearch.Code != http.StatusOK {
		t.Fatalf("按仓库名检索期望 200，实际 %d", wRepoSearch.Code)
	}
	var repoSearchResp listPayload
	_ = json.Unmarshal(wRepoSearch.Body.Bytes(), &repoSearchResp)
	if repoSearchResp.Total != 1 || repoSearchResp.Items[0].FilePath != "missing_dep.proto" {
		t.Fatalf("按仓库名检索期望命中 missing_dep.proto，实际: %+v", repoSearchResp)
	}

	wReasonSearch := doGet("/api/proto-files?pipeline_status=QUARANTINED&search=unexpected%20EOF")
	if wReasonSearch.Code != http.StatusOK {
		t.Fatalf("按 status_reason 检索期望 200，实际 %d", wReasonSearch.Code)
	}
	var reasonSearchResp listPayload
	_ = json.Unmarshal(wReasonSearch.Body.Bytes(), &reasonSearchResp)
	if reasonSearchResp.Total != 1 || reasonSearchResp.Items[0].FilePath != "bad_syntax.proto" {
		t.Fatalf("按 status_reason 检索期望命中 bad_syntax.proto，实际: %+v", reasonSearchResp)
	}
}

func TestListProtoFiles_ArchElementResolutionAndSearch(t *testing.T) {
	r, db := setupProtoDocRouterAndDB(t)
	tree, ver := testutil.SeedDefaultPool(t, db, "ARCHRES")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	// 创建两个挂在同一 Monorepo (platform_repo_id=201) 的模块，各自拥有不同 Subdirectory
	platMonoID := uint(201)
	if err := db.Create(&models.Repository{
		ID:       platMonoID,
		Name:     "mono-arch-repo",
		URL:      "https://git.example.com/mono.git",
		Branch:   "main",
		IsActive: true,
	}).Error; err != nil {
		t.Fatalf("创建平台仓 mono 失败: %v", err)
	}
	modOrder := models.PlatformArchElement{
		Identifier:   "MOD_ARCH_ORDER",
		NameCn:       "订单核心模块",
		NameEn:       "Order Core Module",
		Type:         models.ArchElemTypeModule,
		ParentID:     &tree.Group.ID,
		RepoID:       &platMonoID,
		Subdirectory: "order",
	}
	modPay := models.PlatformArchElement{
		Identifier:   "MOD_ARCH_PAY",
		NameCn:       "支付清算模块",
		NameEn:       "Payment Clear Module",
		Type:         models.ArchElemTypeModule,
		ParentID:     &tree.Group.ID,
		RepoID:       &platMonoID,
		Subdirectory: "pay",
	}
	if err := db.Create(&modOrder).Error; err != nil {
		t.Fatalf("创建 modOrder 失败: %v", err)
	}
	if err := db.Create(&modPay).Error; err != nil {
		t.Fatalf("创建 modPay 失败: %v", err)
	}

	subID := tree.Subsystem.ID
	monoRepo := &models.GitRepo{
		ProductID:          &pid,
		VersionID:          ver.ID,
		SubsystemElementID: &subID,
		SyncEnabled:        true,
		Name:               "mono-arch-repo",
		Provider:           models.GitProviderGitLab,
		RepoURL:            "https://git.example.com/mono.git",
		APIBaseURL:         "https://git.example.com",
		DefaultBranch:      "main",
		AuthType:           models.GitAuthNone,
		PlatformRepoID:     uint64(platMonoID),
		SourceMode:         models.GitSourceModePlatformShared,
	}
	subRepo := &models.GitRepo{
		ProductID:          &pid,
		VersionID:          ver.ID,
		SubsystemElementID: &subID,
		SyncEnabled:        true,
		Name:               "sub-fallback-repo",
		Provider:           models.GitProviderGitLab,
		RepoURL:            "https://git.example.com/sub.git",
		APIBaseURL:         "https://git.example.com",
		DefaultBranch:      "main",
		AuthType:           models.GitAuthNone,
		PlatformRepoID:     202,
		SourceMode:         models.GitSourceModePlatformShared,
	}
	if err := db.Create(monoRepo).Error; err != nil {
		t.Fatalf("创建 monoRepo 失败: %v", err)
	}
	if err := db.Create(subRepo).Error; err != nil {
		t.Fatalf("创建 subRepo 失败: %v", err)
	}
	testutil.BindGovernanceRepo(t, db, *subRepo, 0)

	monoBundle := &models.GitProtoBundle{ProductID: pid, VersionID: ver.ID, GitRepoID: monoRepo.ID, BundleName: "mono-b", TargetSchemaName: "mono-schema"}
	subBundle := &models.GitProtoBundle{ProductID: pid, VersionID: ver.ID, GitRepoID: subRepo.ID, BundleName: "sub-b", TargetSchemaName: "sub-schema"}
	if err := db.Create(monoBundle).Error; err != nil {
		t.Fatalf("创建 monoBundle 失败: %v", err)
	}
	if err := db.Create(subBundle).Error; err != nil {
		t.Fatalf("创建 subBundle 失败: %v", err)
	}

	persistedModID := modPay.ID
	files := []models.ProtoFile{
		{
			GitRepoID:        monoRepo.ID,
			BundleID:         monoBundle.ID,
			TargetSchemaName: "mono-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "pay/broken.proto",
			RepoFilePath:     "pay/broken.proto",
			PackageName:      "pay.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageNormalize,
			StatusReason:     "PARSE_FAILED: L1:1 bad syntax",
			OwnerElementID:   &persistedModID,
		},
		{
			GitRepoID:        monoRepo.ID,
			BundleID:         monoBundle.ID,
			TargetSchemaName: "mono-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "order/broken.proto",
			RepoFilePath:     "order/broken.proto",
			PackageName:      "order.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageNormalize,
			StatusReason:     "PARSE_FAILED: L2:1 bad syntax",
			OwnerElementID:   nil, // 未物化归属，应实时按 Subdirectory 匹配 modOrder
		},
		{
			GitRepoID:        subRepo.ID,
			BundleID:         subBundle.ID,
			TargetSchemaName: "sub-schema",
			Category:         models.ProtoCategoryBusiness,
			FilePath:         "misc/orphan.proto",
			RepoFilePath:     "misc/orphan.proto",
			PackageName:      "misc.v1",
			PipelineStatus:   models.ProtoPipelineQuarantined,
			QuarantineStage:  models.ProtoQuarantineStageCollect,
			StatusReason:     "LFS_POINTER: git-lfs pointer",
		},
	}
	if err := db.Create(&files).Error; err != nil {
		t.Fatalf("写入 ProtoFile 失败: %v", err)
	}

	viewer := createTestUserInDB(t, db, "arch_res_viewer", "viewer")
	jwtToken := generateTestJWT(t, viewer)

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	type archFileItem struct {
		ID                uint64 `json:"id"`
		FilePath          string `json:"file_path"`
		ArchElementID     *uint  `json:"arch_element_id"`
		ArchElementType   string `json:"arch_element_type"`
		ArchElementCode   string `json:"arch_element_code"`
		ArchElementName   string `json:"arch_element_name"`
		ArchSubsystemID   *uint  `json:"arch_subsystem_id"`
		ArchSubsystemName string `json:"arch_subsystem_name"`
	}
	type listResp struct {
		Items []archFileItem `json:"items"`
		Total int            `json:"total"`
	}

	wAll := doGet("/api/proto-files?pipeline_status=QUARANTINED")
	if wAll.Code != http.StatusOK {
		t.Fatalf("QUARANTINED 查询期望 200，实际 %d: %s", wAll.Code, wAll.Body.String())
	}
	var all listResp
	if err := json.Unmarshal(wAll.Body.Bytes(), &all); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if all.Total != 3 || len(all.Items) != 3 {
		t.Fatalf("期望返回 3 条隔离文件，实际: %+v", all)
	}

	byPath := make(map[string]archFileItem, len(all.Items))
	for _, it := range all.Items {
		byPath[it.FilePath] = it
	}

	payItem := byPath["pay/broken.proto"]
	if payItem.ArchElementID == nil || *payItem.ArchElementID != modPay.ID ||
		payItem.ArchElementType != models.ArchElemTypeModule ||
		payItem.ArchElementCode != "MOD_ARCH_PAY" ||
		payItem.ArchElementName != "支付清算模块" ||
		payItem.ArchSubsystemID == nil || *payItem.ArchSubsystemID != tree.Subsystem.ID ||
		payItem.ArchSubsystemName == "" {
		t.Fatalf("持久化归属文件解析异常: %+v", payItem)
	}

	orderItem := byPath["order/broken.proto"]
	if orderItem.ArchElementID == nil || *orderItem.ArchElementID != modOrder.ID ||
		orderItem.ArchElementType != models.ArchElemTypeModule ||
		orderItem.ArchElementCode != "MOD_ARCH_ORDER" ||
		orderItem.ArchElementName != "订单核心模块" ||
		orderItem.ArchSubsystemID == nil || *orderItem.ArchSubsystemID != tree.Subsystem.ID {
		t.Fatalf("未物化 Monorepo 文件实时归属解析异常: %+v", orderItem)
	}

	subItem := byPath["misc/orphan.proto"]
	if subItem.ArchElementID == nil || *subItem.ArchElementID != tree.Subsystem.ID ||
		subItem.ArchElementType != models.ArchElemTypeSubsystem ||
		subItem.ArchElementCode != tree.Subsystem.Identifier {
		t.Fatalf("子系统兜底文件解析异常: %+v", subItem)
	}

	// 按模块中文名检索：应仅命中 order/broken.proto，排除同仓兄弟模块 pay/broken.proto
	wOrder := doGet("/api/proto-files?pipeline_status=QUARANTINED&search=%E8%AE%A2%E5%8D%95%E6%A0%B8%E5%BF%83")
	if wOrder.Code != http.StatusOK {
		t.Fatalf("按模块名称检索期望 200，实际 %d: %s", wOrder.Code, wOrder.Body.String())
	}
	var orderResp listResp
	_ = json.Unmarshal(wOrder.Body.Bytes(), &orderResp)
	if orderResp.Total != 1 || len(orderResp.Items) != 1 || orderResp.Items[0].FilePath != "order/broken.proto" {
		t.Fatalf("按模块名称检索期望仅命中 order/broken.proto，实际: %+v", orderResp)
	}

	// 按模块编码检索：应仅命中 pay/broken.proto
	wPay := doGet("/api/proto-files?pipeline_status=QUARANTINED&search=MOD_ARCH_PAY")
	if wPay.Code != http.StatusOK {
		t.Fatalf("按模块编码检索期望 200，实际 %d: %s", wPay.Code, wPay.Body.String())
	}
	var payResp listResp
	_ = json.Unmarshal(wPay.Body.Bytes(), &payResp)
	if payResp.Total != 1 || len(payResp.Items) != 1 || payResp.Items[0].FilePath != "pay/broken.proto" {
		t.Fatalf("按模块编码检索期望仅命中 pay/broken.proto，实际: %+v", payResp)
	}
}
