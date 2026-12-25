package handlers_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/recorder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

func TestADR46_O1_ObservationPermissionsCrossProductAndPublish(t *testing.T) {
	db := testutil.SetupContractDB(t)
	origDB := models.DB
	origCfg := config.AppConfig
	origOrch := handlers.GetGlobalOrchestrator()
	models.DB = db
	config.AppConfig = config.Config{
		Auth: config.AuthSection{JWTSecret: "adr46-o1-obs-secret-0123456789"},
	}
	orch := recorder.NewOrchestrator(db, nil)
	handlers.InitGlobalOrchestrator(orch)
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
		handlers.ResetGlobalOrchestrator(origOrch)
	})

	treeA, err := models.SeedTestProductTree(db, "ADR46_PROD_A", nil)
	if err != nil {
		t.Fatalf("seed prod A: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "ADR46_PROD_B", nil)
	if err != nil {
		t.Fatalf("seed prod B: %v", err)
	}

	owner, ownerJWT := createTestUser(t, db, "obs-owner", "developer")
	_, memberJWT := createTestUser(t, db, "obs-member", "developer")
	_, adminJWT := createTestUser(t, db, "obs-admin", config.AdminRole)

	// 创建 PRIVATE 会话并写入一条观测记录
	sess := models.RecordingSession{
		ProductID:               treeA.Product.ID,
		SessionNo:               "REC-O1-1",
		Name:                    "O-1 权限验证批次",
		Scope:                   models.ScopePrivate,
		OwnerID:                 owner.ID,
		Status:                  models.SessionStatusCompleted,
		BlindObservationEnabled: true,
		ObservationStatsSummary: datatypes.JSON(`{"pre_sample_hits":5,"persisted_count":1}`),
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	opm := &models.PubsubObservationPartitionManager{}
	now := time.Now().UTC()
	if _, err := opm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("ensure obs partition: %v", err)
	}
	secretPayload := []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02, 0x03, 0x04}
	obs := models.PubsubObservationRecord{
		OccurredAt:     now,
		ProductID:      treeA.Product.ID,
		VersionID:      1,
		AgentID:        1,
		SessionID:      sess.ID,
		SourceSeq:      1,
		ProcessID:      10,
		ArchProcessID:  20,
		Side:           models.EventSideDeliver,
		Topic:          "WAC_STATUS_TOPIC_CHANGED",
		PID:            1234,
		UID:            1000,
		ProcessName:    "wal",
		EnvelopeStatus: models.EnvelopeStatusOK,
		PayloadBytes:   secretPayload,
		PayloadSHA256:  "deadbeef",
		OrigLen:        uint32(len(secretPayload)),
		SampleRate:     1,
	}
	if err := db.Create(&obs).Error; err != nil {
		t.Fatalf("create observation: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	doReq := func(method, path, jwt string, productID uint, body []byte) *httptest.ResponseRecorder {
		var req *http.Request
		if body != nil {
			req = httptest.NewRequest(method, path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		req.Header.Set("Authorization", "Bearer "+jwt)
		req.Header.Set("X-Product-ID", fmt.Sprintf("%d", productID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	listPath := fmt.Sprintf("/api/recording-sessions/%d/pubsub-observations", sess.ID)
	detailPath := fmt.Sprintf("/api/pubsub-observations/%d", obs.ID)

	// 1. PRIVATE 会话：他人访问列表 -> 403；他人访问详情 -> 403
	if w := doReq(http.MethodGet, listPath, memberJWT, treeA.Product.ID, nil); w.Code != http.StatusForbidden {
		t.Fatalf("PRIVATE session list by non-owner got %d, want 403 (body=%s)", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodGet, detailPath, memberJWT, treeA.Product.ID, nil); w.Code != http.StatusForbidden {
		t.Fatalf("PRIVATE session detail by non-owner got %d, want 403 (body=%s)", w.Code, w.Body.String())
	}

	// 2. 跨产品隔离：Product B 下即使是 Owner/Admin 也看不到 Product A 的会话与观测详情 -> 404
	if w := doReq(http.MethodGet, listPath, ownerJWT, treeB.Product.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-product list got %d, want 404", w.Code)
	}
	if w := doReq(http.MethodGet, detailPath, adminJWT, treeB.Product.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-product detail got %d, want 404", w.Code)
	}

	// 3. PRIVATE -> SHARED（发布为共享素材）
	pubPath := fmt.Sprintf("/api/recording-sessions/%d/publish", sess.ID)
	if w := doReq(http.MethodPatch, pubPath, ownerJWT, treeA.Product.ID, nil); w.Code != http.StatusOK {
		t.Fatalf("publish session got %d, want 200 (body=%s)", w.Code, w.Body.String())
	}

	// 4. SHARED 会话（含 PRIVATE -> SHARED）：
	//    - 其他同产品成员可读取列表与统计（200），can_view_payload=false，且响应体绝不包含 payload_bytes 或 secret hex！
	wList := doReq(http.MethodGet, listPath, memberJWT, treeA.Product.ID, nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("SHARED session list by member got %d, want 200 (body=%s)", wList.Code, wList.Body.String())
	}
	if strings.Contains(strings.ToLower(wList.Body.String()), hex.EncodeToString(secretPayload)) ||
		strings.Contains(wList.Body.String(), "payload_bytes") ||
		strings.Contains(wList.Body.String(), "payload_hex") {
		t.Fatalf("O-1 violation: list response leaked raw payload! body=%s", wList.Body.String())
	}
	var listBody struct {
		Total          int64 `json:"total"`
		CanViewPayload bool  `json:"can_view_payload"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listBody.Total != 1 || listBody.CanViewPayload {
		t.Fatalf("unexpected SHARED list meta for non-owner: %+v", listBody)
	}

	//    - 其他同产品成员访问详情（原始载荷 / Hex / 解码 JSON）仍必须返回 403！
	if w := doReq(http.MethodGet, detailPath, memberJWT, treeA.Product.ID, nil); w.Code != http.StatusForbidden {
		t.Fatalf("SHARED session observation detail by non-owner must return 403 (ADR-46 O-1), got %d (body=%s)", w.Code, w.Body.String())
	}

	//    - 会话 Owner 与 Admin 访问详情返回 200 且包含完整 payload_hex
	for _, tc := range []struct {
		name string
		jwt  string
	}{
		{"owner", ownerJWT},
		{"admin", adminJWT},
	} {
		wDet := doReq(http.MethodGet, detailPath, tc.jwt, treeA.Product.ID, nil)
		if wDet.Code != http.StatusOK {
			t.Fatalf("detail by %s got %d, want 200 (body=%s)", tc.name, wDet.Code, wDet.Body.String())
		}
		var det handlers.PubsubObservationDetailDTO
		if err := json.Unmarshal(wDet.Body.Bytes(), &det); err != nil {
			t.Fatalf("unmarshal detail (%s): %v", tc.name, err)
		}
		if det.PayloadHex != hex.EncodeToString(secretPayload) || det.PayloadLen != len(secretPayload) {
			t.Fatalf("detail (%s) payload hex mismatch: got %q len=%d", tc.name, det.PayloadHex, det.PayloadLen)
		}
	}

	// 5. 观测记录尝试用于重放注入一律返回 422 (ADR-46 D4)
	obsID := obs.ID
	_, err = diff.HydrateEventInjectionPlans(context.Background(), db, treeA.Product.ID, sess.ID, []agentproto.EventInjectionPlan{{
		EventRecordID: &obsID,
		Topic:         obs.Topic,
	}})
	if err == nil {
		t.Fatal("expected 422 error when injecting observation record by ID")
	}
	var evErr *diff.EventInjectionValidationError
	if ok := asEventInjectionErr(err, &evErr); !ok || evErr.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 EventInjectionValidationError, got %T %v", err, err)
	}
	_, err = diff.HydrateEventInjectionPlans(context.Background(), db, treeA.Product.ID, sess.ID, []agentproto.EventInjectionPlan{{
		ReferenceType: "OBSERVATION",
		Topic:         obs.Topic,
	}})
	if ok := asEventInjectionErr(err, &evErr); !ok || evErr.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for ReferenceType=OBSERVATION, got %T %v", err, err)
	}

	// 6. 「下次不降采样」观测主题配置读写、63B 长度与通配符校验
	wBad := doReq(http.MethodPut, "/api/pubsub-observations/promoted-topics", ownerJWT, treeA.Product.ID,
		[]byte(`{"topics":["`+strings.Repeat("A", 64)+`"]}`))
	if wBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("promoted topic >63B got %d, want 422", wBad.Code)
	}
	for _, wildcard := range []string{"SWP_*", "AllProcess?", "*"} {
		wWild := doReq(http.MethodPut, "/api/pubsub-observations/promoted-topics", ownerJWT, treeA.Product.ID,
			[]byte(fmt.Sprintf(`{"topics":[%q]}`, wildcard)))
		if wWild.Code != http.StatusUnprocessableEntity {
			t.Fatalf("promoted wildcard topic %q got %d, want 422 (body=%s)", wildcard, wWild.Code, wWild.Body.String())
		}
	}
	wPut := doReq(http.MethodPut, "/api/pubsub-observations/promoted-topics", ownerJWT, treeA.Product.ID,
		[]byte(`{"topics":["AllProcessInfo","SWP_EH_EVENT","AllProcessInfo"]}`))
	if wPut.Code != http.StatusOK {
		t.Fatalf("put promoted topics got %d, want 200 (body=%s)", wPut.Code, wPut.Body.String())
	}
	wGet := doReq(http.MethodGet, "/api/pubsub-observations/promoted-topics", memberJWT, treeA.Product.ID, nil)
	if wGet.Code != http.StatusOK || !strings.Contains(wGet.Body.String(), "SWP_EH_EVENT") {
		t.Fatalf("get promoted topics got %d body=%s", wGet.Code, wGet.Body.String())
	}
}

func asEventInjectionErr(err error, target **diff.EventInjectionValidationError) bool {
	if err == nil {
		return false
	}
	e, ok := err.(*diff.EventInjectionValidationError)
	if ok {
		*target = e
	}
	return ok
}
