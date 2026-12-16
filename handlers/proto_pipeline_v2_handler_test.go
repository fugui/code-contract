package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func seedHandlerPipelineFixture(t *testing.T, db *gorm.DB, tree *models.TestProductTreeFixtures, ver models.ProductVersion) (string, models.GitProtoBundle, models.GitProtoBundle) {
	t.Helper()
	pid := tree.Product.ID
	baseProto := `syntax = "proto3";
package pipe.base.v1;
message PipeMeta { string trace_id = 1; }
`
	bizProto := `syntax = "proto3";
package pipe.biz.v1;
import "pipe/base.proto";
// 管道测试订单服务
service PipeOrderService {
  // 创建订单
  rpc Create(CreatePipeReq) returns (CreatePipeRsp);
}
message CreatePipeReq {
  pipe.base.v1.PipeMeta meta = 1;
  string order_no = 2;
}
message CreatePipeRsp {
  string status = 1;
}
`
	bareBase := initTestBareRepoForHandler(t, map[string]string{
		"pipe/base.proto": baseProto,
	})
	workBase := filepath.Join(filepath.Dir(bareBase), "work")
	bareBiz := initTestBareRepoForHandler(t, map[string]string{
		"pipe/biz.proto": bizProto,
	})

	platBase := commonModels.Repository{
		Name:     "pipe-base-repo",
		URL:      bareBase,
		HTTPURL:  bareBase,
		Branch:   "main",
		IsActive: true,
	}
	platBiz := commonModels.Repository{
		Name:     "pipe-biz-repo",
		URL:      bareBiz,
		HTTPURL:  bareBiz,
		Branch:   "main",
		IsActive: true,
	}
	if err := db.Create(&platBase).Error; err != nil {
		t.Fatalf("create platBase: %v", err)
	}
	if err := db.Create(&platBiz).Error; err != nil {
		t.Fatalf("create platBiz: %v", err)
	}

	if err := db.Model(&tree.Module).Update("repo_id", platBase.ID).Error; err != nil {
		t.Fatalf("bind tree.Module repo_id: %v", err)
	}
	mod2 := models.PlatformArchElement{
		Identifier: tree.Module.Identifier + "_BIZ",
		NameCn:     "管道业务模块",
		NameEn:     tree.Module.Identifier + "_BIZ",
		Type:       models.ArchElemTypeModule,
		ParentID:   &tree.Group.ID,
		RepoID:     &platBiz.ID,
	}
	if err := db.Create(&mod2).Error; err != nil {
		t.Fatalf("create mod2: %v", err)
	}

	repoBase := models.GitRepo{
		ProductID:        &pid,
		VersionID:        ver.ID,
		Name:             "pipe-base-repo",
		PlatformRepoID:   uint64(platBase.ID),
		SourceMode:       models.GitSourceModePlatformShared,
		SyncStrategy:     models.GitSyncStrategyFetchAndRead,
		Provider:         models.GitProviderGitLab,
		RepoURL:          bareBase,
		DefaultBranch:    "main",
		SubsystemSlug:    "pipebase",
		SyncEnabled:      true,
		CollectGlobsJSON: datatypes.JSON([]byte(`["**/*.proto"]`)),
		ProtoStatus:      models.GitRepoProtoStatusPending,
	}
	if err := db.Create(&repoBase).Error; err != nil {
		t.Fatalf("create repoBase: %v", err)
	}
	bBase := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repoBase.ID,
		BundleName:       "pipe-base",
		TargetSchemaName: "pipe-base-schema",
		Category:         models.ProtoCategoryBaseLib,
		SubdirPath:       ".",
		AutoCompile:      true,
	}
	if err := db.Create(&bBase).Error; err != nil {
		t.Fatalf("create bBase: %v", err)
	}

	repoBiz := models.GitRepo{
		ProductID:        &pid,
		VersionID:        ver.ID,
		Name:             "pipe-biz-repo",
		PlatformRepoID:   uint64(platBiz.ID),
		SourceMode:       models.GitSourceModePlatformShared,
		SyncStrategy:     models.GitSyncStrategyFetchAndRead,
		Provider:         models.GitProviderGitLab,
		RepoURL:          bareBiz,
		DefaultBranch:    "main",
		SubsystemSlug:    "pipebiz",
		SyncEnabled:      true,
		CollectGlobsJSON: datatypes.JSON([]byte(`["**/*.proto"]`)),
		ProtoStatus:      models.GitRepoProtoStatusPending,
	}
	if err := db.Create(&repoBiz).Error; err != nil {
		t.Fatalf("create repoBiz: %v", err)
	}
	bBiz := models.GitProtoBundle{
		ProductID:        pid,
		VersionID:        ver.ID,
		GitRepoID:        repoBiz.ID,
		BundleName:       "pipe-biz",
		TargetSchemaName: "pipe-biz-schema",
		Category:         models.ProtoCategoryBusiness,
		SubdirPath:       ".",
		AutoCompile:      true,
	}
	if err := db.Create(&bBiz).Error; err != nil {
		t.Fatalf("create bBiz: %v", err)
	}
	return workBase, bBase, bBiz
}

func TestProtoPipelineV2API_ClosureRBACStaleLockAndArchivedGuard(t *testing.T) {
	r, db := setupRouterAndDB(t)
	oldCodes := config.AppConfig.Storage.CodesDir
	oldProtos := config.AppConfig.Storage.ProtosDir
	oldSharedWrite := config.AppConfig.Storage.SharedWriteEnabled
	oldPrivateFetch := config.AppConfig.Storage.PrivateRefFetchEnabled
	config.AppConfig.Storage.CodesDir = t.TempDir()
	config.AppConfig.Storage.ProtosDir = t.TempDir()
	config.AppConfig.Storage.SharedWriteEnabled = true
	config.AppConfig.Storage.PrivateRefFetchEnabled = true
	config.ApplyProtoPipelineDefaults(&config.AppConfig.ProtoPipeline)
	defer func() {
		config.AppConfig.Storage.CodesDir = oldCodes
		config.AppConfig.Storage.ProtosDir = oldProtos
		config.AppConfig.Storage.SharedWriteEnabled = oldSharedWrite
		config.AppConfig.Storage.PrivateRefFetchEnabled = oldPrivateFetch
	}()

	admin := createTestUserInDB(t, db, "pipe_admin", config.AdminRole)
	normal := createTestUserInDB(t, db, "pipe_viewer", "user")
	adminToken := generateTestJWT(t, admin)
	viewerToken := generateTestJWT(t, normal)
	tree, ver := testutil.SeedDefaultPool(t, db, "PIPE_V2")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	doReq := func(method, path, token string, payload any) *httptest.ResponseRecorder {
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. 已废止的 UPLOAD_PB / ONLINE_COMPILE 路由必须返回 404
	if w := doReq(http.MethodPost, "/api/proto-schemas", adminToken, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("POST /api/proto-schemas 应返回 404，实际 %d", w.Code)
	}
	if w := doReq(http.MethodPost, "/api/proto-schemas/compile", adminToken, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("POST /api/proto-schemas/compile 应返回 404，实际 %d", w.Code)
	}

	// 2. 历史归档来源（UPLOAD_PB / ONLINE_COMPILE）激活 / 批量激活路由已下线返回 410 Gone
	var archSchema *models.ProtoSchema
	if err := models.WithPool(db, pid, ver.ID, func(tx *gorm.DB) error {
		reg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		var cErr error
		archSchema, _, _, cErr = reg.CompileAndSaveSchema(context.Background(), decoder.CompileProtoBundleInput{
			ProductID:    pid,
			Name:         "legacy-archived",
			Category:     models.ProtoCategoryBusiness,
			Files:        map[string]string{"legacy/arch.proto": "syntax = \"proto3\"; package legacy.v1; message M { string id = 1; }"},
			AutoActivate: false,
			SourceType:   models.ProtoSourceUploadPB,
			OperatorID:   admin.ID,
		})
		return cErr
	}); err != nil {
		t.Fatalf("构造归档 Schema 失败: %v", err)
	}
	if w := doReq(http.MethodPost, fmt.Sprintf("/api/proto-schemas/%d/activate", archSchema.ID), adminToken, map[string]any{}); w.Code != http.StatusGone || !bytes.Contains(w.Body.Bytes(), []byte("CONTRACT_HISTORY_REMOVED")) {
		t.Fatalf("已退役的激活接口期望 410 CONTRACT_HISTORY_REMOVED，实测 %d: %s", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodPost, "/api/proto-schemas/batch-activate", adminToken, map[string]any{"schema_ids": []uint64{archSchema.ID}}); w.Code != http.StatusGone || !bytes.Contains(w.Body.Bytes(), []byte("CONTRACT_HISTORY_REMOVED")) {
		t.Fatalf("已退役的批量激活接口期望 410 CONTRACT_HISTORY_REMOVED，实测 %d: %s", w.Code, w.Body.String())
	}

	// 3. 普通用户无权触发发布与流水线写接口 -> 403；只读 overview 允许 -> 200
	if w := doReq(http.MethodPost, "/api/proto-pipeline/run", viewerToken, map[string]any{"from_stage": "RECONCILE"}); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户触发流水线期望 403，实际 %d", w.Code)
	}
	if w := doReq(http.MethodPost, "/api/proto-pipeline/publish", viewerToken, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户触发发布期望 403，实际 %d", w.Code)
	}
	if w := doReq(http.MethodGet, "/api/proto-pipeline/overview", viewerToken, nil); w.Code != http.StatusOK {
		t.Fatalf("普通用户查看流水线概览期望 200，实际 %d: %s", w.Code, w.Body.String())
	}

	// 4. 构造双仓拓扑，验证阶段 ③ 未协调直接 publish -> 409 RECONCILE_STALE
	workBase, _, _ := seedHandlerPipelineFixture(t, db, &tree, ver)
	if w := doReq(http.MethodPost, "/api/proto-pipeline/publish", adminToken, map[string]any{}); w.Code != http.StatusConflict || !bytes.Contains(w.Body.Bytes(), []byte("RECONCILE_STALE")) {
		t.Fatalf("未先协调直接发布期望 409 RECONCILE_STALE，实测 %d: %s", w.Code, w.Body.String())
	}

	// 5. 全局互斥锁占用测试 -> 409 PIPELINE_LOCKED + lock_holder
	lk, lErr := gitclient.TryAcquirePipelineLock(context.Background(), db, gitclient.PipelineLockHolder{
		ProductID: pid,
		VersionID: ver.ID,
		JobType:   "PIPELINE_RUN",
		JobID:     777,
		Holder:    "other-admin",
	})
	if lErr != nil {
		t.Fatalf("获取测试流水线锁失败: %v", lErr)
	}
	wLock := doReq(http.MethodPost, "/api/proto-pipeline/run", adminToken, map[string]any{"cache_policy": "FETCH_MISSING", "sync": true})
	if wLock.Code != http.StatusConflict || !bytes.Contains(wLock.Body.Bytes(), []byte("PIPELINE_LOCKED")) || !bytes.Contains(wLock.Body.Bytes(), []byte("other-admin")) {
		lk.Release()
		t.Fatalf("并发触发期望 409 PIPELINE_LOCKED 并携带 lock_holder，实测 %d: %s", wLock.Code, wLock.Body.String())
	}
	lk.Release()

	// 6. 一键全阶段流水线同步执行 -> 采集 + 收敛 + 拓扑激活 + 文档重建
	wRun := doReq(http.MethodPost, "/api/proto-pipeline/run", adminToken, map[string]any{
		"cache_policy": "FETCH_MISSING",
		"sync":         true,
	})
	if wRun.Code != http.StatusOK {
		t.Fatalf("执行全阶段同步流水线失败 (%d): %s", wRun.Code, wRun.Body.String())
	}
	var runResp struct {
		PipelineRun models.ProtoPipelineRun `json:"pipeline_run"`
	}
	if err := json.Unmarshal(wRun.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("解析 run 响应失败: %v", err)
	}
	if runResp.PipelineRun.Status != models.PipelineRunStatusCompleted || runResp.PipelineRun.ReconcileRunID == nil || runResp.PipelineRun.PublishRunID == nil {
		t.Fatalf("流水线运行状态或关联 ID 异常: %+v", runResp.PipelineRun)
	}

	// 查询 GET /runs/:runId、/publish-runs/latest、/archived-external-schemas、/overview
	if w := doReq(http.MethodGet, fmt.Sprintf("/api/proto-pipeline/runs/%d", runResp.PipelineRun.ID), viewerToken, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /runs/:runId 失败 (%d): %s", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodGet, "/api/proto-pipeline/publish-runs/latest", viewerToken, nil); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("COMPLETED")) {
		t.Fatalf("GET /publish-runs/latest 失败 (%d): %s", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodGet, "/api/proto-pipeline/archived-external-schemas", viewerToken, nil); w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("legacy-archived")) {
		t.Fatalf("GET /archived-external-schemas 未返回遗留归档资产 (%d): %s", w.Code, w.Body.String())
	}

	// 7. 推送破坏性变更至裸仓并按阶段执行：COLLECT -> overview(reconcile_stale=true) -> RECONCILE -> PREVIEW publish -> approve-breaking
	breakBase := `syntax = "proto3";
package pipe.base.v1;
message PipeMeta { int64 trace_id = 1; }
`
	if err := os.WriteFile(filepath.Join(workBase, "pipe", "base.proto"), []byte(breakBase), 0644); err != nil {
		t.Fatalf("写入破坏性 base.proto 失败: %v", err)
	}
	for _, args := range [][]string{{"commit", "-am", "break trace_id type"}, {"push", "origin", "main"}} {
		cmd := exec.Command("git", append([]string{"-C", workBase, "-c", "user.email=test@example.org", "-c", "user.name=Test"}, args...)...)
		if out, cErr := cmd.CombinedOutput(); cErr != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, cErr, string(out))
		}
	}

	wSync := doReq(http.MethodPost, "/api/git-repos/sync-all", adminToken, map[string]any{
		"scope":        "ALL",
		"cache_policy": "FETCH_MISSING",
		"sync":         true,
	})
	if wSync.Code != http.StatusAccepted {
		t.Fatalf("sync-all 失败 (%d): %s", wSync.Code, wSync.Body.String())
	}
	var syncJob models.ProtoSyncJob
	if err := json.Unmarshal(wSync.Body.Bytes(), &syncJob); err != nil || syncJob.ID == 0 {
		t.Fatalf("解析 sync-all 响应失败: %v %s", err, wSync.Body.String())
	}

	wOv := doReq(http.MethodGet, "/api/proto-pipeline/overview", viewerToken, nil)
	if wOv.Code != http.StatusOK || !bytes.Contains(wOv.Body.Bytes(), []byte(`"reconcile_stale":true`)) {
		t.Fatalf("采集新提交后 overview 应标记 reconcile_stale=true，实测 %d: %s", wOv.Code, wOv.Body.String())
	}

	wRec := doReq(http.MethodPost, "/api/proto-governance/reconcile-pool", adminToken, map[string]any{
		"sync":        true,
		"sync_job_id": syncJob.ID,
	})
	if wRec.Code != http.StatusOK {
		t.Fatalf("reconcile-pool 失败 (%d): %s", wRec.Code, wRec.Body.String())
	}
	var recResp struct {
		Run models.ProtoPoolReconcileRun `json:"run"`
	}
	if err := json.Unmarshal(wRec.Body.Bytes(), &recResp); err != nil || recResp.Run.ID == 0 {
		t.Fatalf("解析 reconcile-pool 响应失败: %v %s", err, wRec.Body.String())
	}

	wPrev := doReq(http.MethodPost, "/api/proto-pipeline/publish", adminToken, map[string]any{
		"reconcile_run_id": recResp.Run.ID,
		"publish_mode":     "PREVIEW",
	})
	if wPrev.Code != http.StatusOK {
		t.Fatalf("PREVIEW publish 失败 (%d): %s", wPrev.Code, wPrev.Body.String())
	}
	var prevOut struct {
		Run     models.ProtoPublishRun      `json:"run"`
		Details gitclient.PublishRunDetails `json:"details"`
	}
	_ = json.Unmarshal(wPrev.Body.Bytes(), &prevOut)
	if prevOut.Run.Status != models.PublishRunStatusPartialBlocked || len(prevOut.Details.BreakingItems) == 0 {
		t.Fatalf("破坏性变更 PREVIEW 发布应进入 PARTIAL_BLOCKED 并带风险预告, got %+v details=%+v", prevOut.Run, prevOut.Details)
	}
	var breakingSchemaIDs []uint64
	for _, item := range prevOut.Details.BreakingItems {
		breakingSchemaIDs = append(breakingSchemaIDs, item.SchemaID)
	}

	wConf := doReq(http.MethodPost, fmt.Sprintf("/api/proto-pipeline/publish-runs/%d/approve-breaking", prevOut.Run.ID), adminToken, map[string]any{
		"schema_ids":      breakingSchemaIDs,
		"breaking_reason": "测试环境审批通过破坏性变更",
	})
	if wConf.Code != http.StatusOK || !bytes.Contains(wConf.Body.Bytes(), []byte("COMPLETED")) {
		t.Fatalf("approve-breaking 期望 200 COMPLETED，实测 %d: %s", wConf.Code, wConf.Body.String())
	}

	// 验证 approve-breaking 生效后自动生成了破坏性变更审计事件并反映在 overview.stage4.open_breaking_audit_count
	wOvAfter := doReq(http.MethodGet, "/api/proto-pipeline/overview", viewerToken, nil)
	if wOvAfter.Code != http.StatusOK || !bytes.Contains(wOvAfter.Body.Bytes(), []byte(`"open_breaking_audit_count":1`)) {
		t.Fatalf("approve-breaking 生效后 overview.stage4.open_breaking_audit_count 期望为 1，实测 %d: %s", wOvAfter.Code, wOvAfter.Body.String())
	}
}

// TestSC33_EndToEnd_SandboxPublishToDocsAndSources 验证 SC-33 端到端全链路：
// 阶段 ③+④ 一键发布成功后，消费侧 /api/proto-docs/tree、服务详情、/api/catalog/services、
// 跨包依赖图、/api/proto-files 均可立即检出活跃符号与文件正文，同时废止的外部上传接口维持 404。
func TestSC33_EndToEnd_SandboxPublishToDocsAndSources(t *testing.T) {
	r, db := setupRouterAndDB(t)
	oldCodes := config.AppConfig.Storage.CodesDir
	oldProtos := config.AppConfig.Storage.ProtosDir
	oldSharedWrite := config.AppConfig.Storage.SharedWriteEnabled
	oldPrivateFetch := config.AppConfig.Storage.PrivateRefFetchEnabled
	config.AppConfig.Storage.CodesDir = t.TempDir()
	config.AppConfig.Storage.ProtosDir = t.TempDir()
	config.AppConfig.Storage.SharedWriteEnabled = true
	config.AppConfig.Storage.PrivateRefFetchEnabled = true
	config.ApplyProtoPipelineDefaults(&config.AppConfig.ProtoPipeline)
	defer func() {
		config.AppConfig.Storage.CodesDir = oldCodes
		config.AppConfig.Storage.ProtosDir = oldProtos
		config.AppConfig.Storage.SharedWriteEnabled = oldSharedWrite
		config.AppConfig.Storage.PrivateRefFetchEnabled = oldPrivateFetch
	}()

	admin := createTestUserInDB(t, db, "sc33_admin", config.AdminRole)
	viewer := createTestUserInDB(t, db, "sc33_viewer", "user")
	adminToken := generateTestJWT(t, admin)
	viewerToken := generateTestJWT(t, viewer)
	tree, ver := testutil.SeedDefaultPool(t, db, "SC33")
	pid := tree.Product.ID
	pidHeader := strconv.FormatUint(uint64(pid), 10)

	doReq := func(method, path, token string, payload any) *httptest.ResponseRecorder {
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Product-Id", pidHeader)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	seedHandlerPipelineFixture(t, db, &tree, ver)

	// 1. 触发端到端全阶段流水线同步执行
	wRun := doReq(http.MethodPost, "/api/proto-pipeline/run", adminToken, map[string]any{
		"cache_policy": "FETCH_MISSING",
		"sync":         true,
	})
	if wRun.Code != http.StatusOK || !bytes.Contains(wRun.Body.Bytes(), []byte(`"COMPLETED"`)) {
		t.Fatalf("SC-33 一键流水线执行期望 200 COMPLETED，实测 %d: %s", wRun.Code, wRun.Body.String())
	}

	// 2. 消费侧文档树与服务参考详情立即可见
	wTree := doReq(http.MethodGet, "/api/proto-docs/tree", viewerToken, nil)
	if wTree.Code != http.StatusOK || !bytes.Contains(wTree.Body.Bytes(), []byte("pipe.biz.v1.PipeOrderService")) {
		t.Fatalf("GET /api/proto-docs/tree 期望包含 pipe.biz.v1.PipeOrderService，实测 %d: %s", wTree.Code, wTree.Body.String())
	}
	wDetail := doReq(http.MethodGet, "/api/proto-docs/services/pipe.biz.v1.PipeOrderService", viewerToken, nil)
	if wDetail.Code != http.StatusOK || !bytes.Contains(wDetail.Body.Bytes(), []byte("CreatePipeReq")) {
		t.Fatalf("GET /api/proto-docs/services/... 期望返回 200 且含 CreatePipeReq，实测 %d: %s", wDetail.Code, wDetail.Body.String())
	}

	// 3. 统一契约目录与跨包依赖关系图立即可见
	wCat := doReq(http.MethodGet, "/api/catalog/services", viewerToken, nil)
	if wCat.Code != http.StatusOK {
		t.Fatalf("GET /api/catalog/services 期望 200，实测 %d: %s", wCat.Code, wCat.Body.String())
	}
	wGraph := doReq(http.MethodGet, "/api/proto-schemas/dependencies-graph", viewerToken, nil)
	if wGraph.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-schemas/dependencies-graph 期望 200，实测 %d: %s", wGraph.Code, wGraph.Body.String())
	}
	var graphResp struct {
		Nodes []struct {
			ID         uint64  `json:"id"`
			Name       string  `json:"name"`
			SourceType string  `json:"source_type"`
			GitRepoID  *uint64 `json:"git_repo_id"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(wGraph.Body.Bytes(), &graphResp); err != nil {
		t.Fatalf("解析 dependencies-graph 失败: %v", err)
	}
	if len(graphResp.Nodes) == 0 || graphResp.Nodes[0].GitRepoID == nil || *graphResp.Nodes[0].GitRepoID == 0 {
		t.Fatalf("dependencies-graph 节点应返回 git_repo_id，实测: %s", wGraph.Body.String())
	}

	// 4. 源码定位可检出对应 .proto 文件及内容
	wFiles := doReq(http.MethodGet, "/api/proto-files?page=1&page_size=20", viewerToken, nil)
	if wFiles.Code != http.StatusOK || !bytes.Contains(wFiles.Body.Bytes(), []byte("pipe/biz.proto")) {
		t.Fatalf("GET /api/proto-files 期望检出 pipe/biz.proto，实测 %d: %s", wFiles.Code, wFiles.Body.String())
	}

	// 5. 全站自封闭复核：已下线的外部上传/在线直编入口保持 404
	if w := doReq(http.MethodPost, "/api/proto-schemas", adminToken, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("POST /api/proto-schemas 应保持 404，实测 %d", w.Code)
	}
	if w := doReq(http.MethodPost, "/api/proto-schemas/compile", adminToken, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("POST /api/proto-schemas/compile 应保持 404，实测 %d", w.Code)
	}
}
