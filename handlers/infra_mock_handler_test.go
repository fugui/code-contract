package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestInfraMockFixtures_CRUDAndRBAC(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, userToken := createTestUser(t, db, "infra_user", "member")
	_, adminToken := createTestUser(t, db, "infra_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "INFRA_MOCK")
	prodID := strconv.FormatUint(uint64(tree.Product.ID), 10)

	// 1. 普通用户禁止写接口 (403)
	createBody, _ := json.Marshal(map[string]any{
		"service_name":     "ExceptionHandleService-ExceptionHandleService",
		"operation":        "GetExceptionConfig",
		"status_code":      0,
		"rsp_payload_json": map[string]any{},
		"description":      "EH 配置查询默认兜底",
	})
	reqForbid := httptest.NewRequest(http.MethodPost, "/api/infra-mocks", bytes.NewReader(createBody))
	reqForbid.Header.Set("Authorization", "Bearer "+userToken)
	reqForbid.Header.Set("Content-Type", "application/json")
	reqForbid.Header.Set("X-Product-Id", prodID)
	wForbid := httptest.NewRecorder()
	r.ServeHTTP(wForbid, reqForbid)
	if wForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin POST /api/infra-mocks, got %d", wForbid.Code)
	}

	// 2. 管理员创建成功 (201)，且自动合成成对 CROS RPC 帧
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/infra-mocks", bytes.NewReader(createBody))
	reqCreate.Header.Set("Authorization", "Bearer "+adminToken)
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("X-Product-Id", prodID)
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 for POST /api/infra-mocks, got %d body=%s", wCreate.Code, wCreate.Body.String())
	}
	var created models.InfraMockFixture
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created failed: %v", err)
	}
	if created.ID == 0 || !created.Enabled {
		t.Fatalf("unexpected created fixture: %+v", created)
	}

	// 验证落库 RawReqPacket / RawRspPacket 非空
	var stored models.InfraMockFixture
	if err := db.First(&stored, created.ID).Error; err != nil {
		t.Fatalf("reload fixture failed: %v", err)
	}
	if len(stored.RawReqPacket) == 0 || len(stored.RawRspPacket) == 0 {
		t.Fatalf("expected synthesized CROS packets persisted, got req=%d rsp=%d", len(stored.RawReqPacket), len(stored.RawRspPacket))
	}

	// 3. 普通用户可读列表 (GET /api/infra-mocks)
	reqList := httptest.NewRequest(http.MethodGet, "/api/infra-mocks", nil)
	reqList.Header.Set("Authorization", "Bearer "+userToken)
	reqList.Header.Set("X-Product-Id", prodID)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("expected 200 for GET /api/infra-mocks, got %d", wList.Code)
	}
	var listResp struct {
		Items []models.InfraMockFixture `json:"items"`
		Total int                       `json:"total"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if listResp.Total != 1 || len(listResp.Items) != 1 {
		t.Fatalf("expected 1 fixture in list, got %+v", listResp)
	}

	// 4. 管理员更新停用 + 删除
	updBody, _ := json.Marshal(map[string]any{"enabled": false, "description": "已停用"})
	reqUpd := httptest.NewRequest(http.MethodPut, "/api/infra-mocks/"+strconv.FormatUint(created.ID, 10), bytes.NewReader(updBody))
	reqUpd.Header.Set("Authorization", "Bearer "+adminToken)
	reqUpd.Header.Set("Content-Type", "application/json")
	reqUpd.Header.Set("X-Product-Id", prodID)
	wUpd := httptest.NewRecorder()
	r.ServeHTTP(wUpd, reqUpd)
	if wUpd.Code != http.StatusOK {
		t.Fatalf("expected 200 for PUT /api/infra-mocks/:id, got %d body=%s", wUpd.Code, wUpd.Body.String())
	}

	reqDel := httptest.NewRequest(http.MethodDelete, "/api/infra-mocks/"+strconv.FormatUint(created.ID, 10), nil)
	reqDel.Header.Set("Authorization", "Bearer "+adminToken)
	reqDel.Header.Set("X-Product-Id", prodID)
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, reqDel)
	if wDel.Code != http.StatusOK {
		t.Fatalf("expected 200 for DELETE /api/infra-mocks/:id, got %d body=%s", wDel.Code, wDel.Body.String())
	}
}
