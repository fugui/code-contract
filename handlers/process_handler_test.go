package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestListProcessesByArchProcessBeforePagination(t *testing.T) {
	db := testutil.SetupContractDB(t)
	router, _ := setupGoldenSuiteTestServer(t, db)
	owner, ownerToken := createTestUser(t, db, "wal_owner", "developer")
	_, viewerToken := createTestUser(t, db, "wal_viewer", "developer")
	agents := []models.Agent{
		{Name: "devbench", Endpoint: "http://devbench:9090", Scope: models.ScopeShared, Status: models.AgentStatusOnline},
		{Name: "aohao", Endpoint: "http://aohao:9090", Scope: models.ScopePrivate, OwnerID: &owner.ID, Status: models.AgentStatusOnline},
	}
	arches := []models.ArchProcess{{Code: "other", Name: "其他进程"}, {Code: "wal", Name: "WAL"}}
	if err := db.Create(&agents).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&arches).Error; err != nil {
		t.Fatal(err)
	}
	processes := []models.Process{
		{AgentID: agents[0].ID, ArchProcessID: arches[0].ID, EffectiveListenPort: 17285},
		{AgentID: agents[0].ID, ArchProcessID: arches[1].ID, EffectiveListenPort: 17286, ProbeStatus: models.ProbeStatusReady},
		{AgentID: agents[1].ID, ArchProcessID: arches[1].ID, EffectiveListenPort: 17286, ProbeStatus: models.ProbeStatusReady},
	}
	if err := db.Create(&processes).Error; err != nil {
		t.Fatal(err)
	}

	filter := fmt.Sprintf("&arch_process_id=%d", arches[1].ID)
	for _, tc := range []struct {
		name, token, query string
		status, total      int
		wantID             uint64
	}{
		{"未筛选保留原排序", viewerToken, "", 200, 2, processes[0].ID},
		{"首屏仅返回同构共享进程", viewerToken, filter, 200, 1, processes[1].ID},
		{"本人可见第二页私有进程", ownerToken, filter + "&page=2", 200, 2, processes[2].ID},
		{"无匹配", viewerToken, "&arch_process_id=999999", 200, 0, 0},
		{"非法蓝图", viewerToken, "&arch_process_id=bad", 400, 0, 0},
		{"蓝图为零", viewerToken, "&arch_process_id=0", 400, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/processes?page_size=1"+tc.query, nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("期望状态码 %d，实际 %d，响应 %s", tc.status, w.Code, w.Body.String())
			}
			if tc.status != http.StatusOK {
				return
			}
			var result struct {
				Items []models.Process
				Total int
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Total != tc.total || len(result.Items) != min(1, tc.total) || (tc.wantID != 0 && result.Items[0].ID != tc.wantID) {
				t.Fatalf("期望总数 %d、进程 ID %d，实际 %+v", tc.total, tc.wantID, result)
			}
		})
	}
}
