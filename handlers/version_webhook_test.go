package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/gitclient"
	"code-contract/models"
	"gorm.io/gorm"
)

func TestVersionWebhooks(t *testing.T) {
	t.Setenv("CONTRACT_CRYPTO_KEY", "m26-mr-handler-crypto-key-32byte")
	r, db := setupProtoDocRouterAndDB(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	tree, e := models.SeedTestProductTree(db, "MRPOOL", nil)
	must(e)
	pid := tree.Product.ID
	remote := initTestBareRepoForHandler(t, map[string]string{"pg/order.proto": `syntax="proto3";package orders; message Req{string id=1;} message Rsp{} service Order {rpc Create (Req) returns(Rsp);}`})
	p := models.Repository{Name: "order", URL: remote, Branch: "main", IsActive: true}
	must(db.Create(&p).Error)
	must(db.Model(&tree.Module).Update("repo_id", p.ID).Error)
	must(models.UpgradeContractPools(db, func(*gorm.DB, models.ProductVersion) error { return nil }))
	base, e := models.ResolveProductVersion(db, pid, 0, true)
	must(e)
	dev := models.ProductVersion{ProductID: pid, VersionCode: "DEV", Name: "开发", TargetBranch: "main"}
	must(db.Create(&dev).Error)
	config.AppConfig.Storage = config.StorageSection{Root: t.TempDir(), PrivateRefFetchEnabled: true}
	sched := gitclient.NewSyncScheduler(db, nil, nil, &config.AppConfig)
	old := handlers.GetGlobalSyncScheduler()
	handlers.InitGlobalSyncScheduler(sched)
	defer handlers.InitGlobalSyncScheduler(old)
	must(sched.RunVersionTarget(context.Background(), gitclient.VersionTarget{ProductID: pid, VersionID: base.ID}, "push"))
	var repo models.GitRepo
	must(db.Where("version_id=? AND platform_repo_id=?", base.ID, p.ID).First(&repo).Error)
	const token = "mr-signed-test"
	must(repo.SetWebhookSecret(token))
	must(db.Model(&repo).Updates(map[string]any{"provider": models.GitProviderGitLab, "webhook_secret_enc": repo.WebhookSecretEnc}).Error)
	send := func(path, key string, body any, status int) string {
		t.Helper()
		raw, err := json.Marshal(body)
		must(err)
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/webhooks/git-%s/%d?sync=true", path, repo.ID), bytes.NewReader(raw))
		req.Header.Set("X-Gitlab-Token", key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("预期 %d 得到 %d %s", status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	push := map[string]any{"ref": "refs/heads/main", "after": "late"}
	send("sync", "bad", push, 401)
	if s := send("sync", token, map[string]string{"ref": "refs/tags/main"}, 202); !strings.Contains(s, "NO_MATCH") {
		t.Fatal(s)
	}
	if s := send("sync", token, push, 202); strings.Count(s, "version_id") != 2 {
		t.Fatal(s)
	}
	check := func(table any, n int64) {
		t.Helper()
		var rows int64
		must(db.Model(table).Count(&rows).Error)
		if rows != n {
			t.Fatalf("%T 得到 %d 预期 %d", table, rows, n)
		}
	}
	check(&models.ProtoSchema{}, 2)
	check(&models.ProtoPipelineRun{}, 2)
	must(db.Model(&dev).Update("fallback_branches_json", `["other"]`).Error)
	mr := map[string]any{"mr_iid": 12, "source_branch": "feature", "target_branch": "other", "head_commit_sha": "sha1", "patch_files": []map[string]any{{"new_path": "pg/order.proto", "change_type": "MODIFIED", "content": "syntax=;"}}}
	send("mr", "bad", mr, 401)
	if s := send("mr", token, mr, 202); !strings.Contains(s, "NO_MATCH") {
		t.Fatal(s)
	}
	must(db.Model(&dev).Update("fallback_branches_json", `[]`).Error)
	mr["target_branch"] = "main"
	for i := range 2 {
		s := send("mr", token, mr, 202)
		if !strings.Contains(s, `"summary":"FAILED"`) || !strings.Contains(s, fmt.Sprintf(`"version_id":%d`, base.ID)) || !strings.Contains(s, fmt.Sprintf(`"version_id":%d`, dev.ID)) || !strings.Contains(s, fmt.Sprintf(`"deduplicated":%t`, i > 0)) {
			t.Fatal(s)
		}
	}
	check(&models.MRCheckRun{}, 2)
	// 同一 MR 的提交未变，只有 DEV 的契约基线变化，仅 DEV 需要重新检查。
	prev, err := models.ResolveProductVersion(db, pid, dev.ID, false)
	must(err)
	must(db.Model(&dev).Update("active_fingerprint", "next-baseline").Error)
	if s := send("mr", token, mr, 202); !strings.Contains(s, "next-baseline") {
		t.Error("未使用新基线", s)
	}
	check(&models.MRCheckRun{}, 3)
	must(db.Model(&dev).Update("active_fingerprint", prev.ActiveFingerprint).Error)
	mr["event_phase"] = models.MREventPhaseMainMerge
	mr["patch_files"] = []map[string]string{{"new_path": "pg/order.proto", "change_type": "MODIFIED", "content": `syntax="proto3"; package stale; message Stale{}`}}
	send("mr", token, mr, 202)
	check(&models.ProtoSchema{}, 2)
	check(&models.ProtoPipelineRun{}, 2)
	var ops []models.ProtoOperation
	must(db.Find(&ops).Error)
	if len(ops) != 2 || ops[0].Operation != "Create" || ops[1].Operation != "Create" {
		t.Fatal("合入绕过整池发布", ops)
	}
}
