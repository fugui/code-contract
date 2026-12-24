package handlers_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func buildEventTestFDS(t *testing.T, files ...*descriptorpb.FileDescriptorProto) []byte {
	t.Helper()
	b, err := proto.Marshal(&descriptorpb.FileDescriptorSet{File: files})
	if err != nil {
		t.Fatalf("marshal FDS: %v", err)
	}
	return b
}

func makeEventProtoFile(name, pkg string, msgNames ...string) *descriptorpb.FileDescriptorProto {
	fp := &descriptorpb.FileDescriptorProto{
		Name:        proto.String(name),
		Syntax:      proto.String("proto3"),
		MessageType: make([]*descriptorpb.DescriptorProto, 0, len(msgNames)),
	}
	if pkg != "" {
		fp.Package = proto.String(pkg)
	}
	for _, mn := range msgNames {
		fp.MessageType = append(fp.MessageType, &descriptorpb.DescriptorProto{
			Name: proto.String(mn),
			Field: []*descriptorpb.FieldDescriptorProto{
				{
					Name:     proto.String("code"),
					Number:   proto.Int32(1),
					Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:     descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
					JsonName: proto.String("code"),
				},
				{
					Name:     proto.String("state"),
					Number:   proto.Int32(2),
					Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					JsonName: proto.String("state"),
				},
			},
		})
	}
	return fp
}

func seedActiveProtoSchemaInVersion(t *testing.T, db *gorm.DB, productID, versionID uint, name string, ownFiles []string, fdsBytes []byte) string {
	t.Helper()
	filesJSON, _ := json.Marshal(ownFiles)
	err := models.WithPoolTx(db, productID, versionID, nil, func(tx *gorm.DB) error {
		schema := models.ProtoSchema{
			ProductID:       productID,
			VersionID:       versionID,
			Name:            name,
			Category:        models.ProtoCategoryBusiness,
			Version:         1,
			IsActive:        true,
			FileName:        name + ".pb",
			FileSHA256:      fmt.Sprintf("sha-%s-%d", name, versionID),
			FileSize:        len(fdsBytes),
			ProtoFiles:      datatypes.JSON(filesJSON),
			DescriptorBytes: fdsBytes,
			SourceType:      models.ProtoSourceGitPipeline,
		}
		return tx.Create(&schema).Error
	})
	if err != nil {
		t.Fatalf("seed schema %s in version %d: %v", name, versionID, err)
	}
	fp := fmt.Sprintf("fp-v%d-%s", versionID, name)
	if err := db.Model(&models.ProductVersion{}).Where("id = ?", versionID).Update("active_fingerprint", fp).Error; err != nil {
		t.Fatalf("update active_fingerprint: %v", err)
	}
	return fp
}

func TestADR46_M46B_CatalogImportAuthDryRunAndLockedSnapshot(t *testing.T) {
	db := testutil.SetupContractDB(t)
	origDB := models.DB
	origCfg := config.AppConfig
	models.DB = db
	config.AppConfig = config.Config{Auth: config.AuthSection{JWTSecret: "adr46-m46b-cat-secret-0123456789"}}
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	tree, err := models.SeedTestProductTree(db, "ADR46_CAT_PROD", nil)
	if err != nil {
		t.Fatalf("seed product tree: %v", err)
	}
	ver, err := models.ResolveProductVersion(db, tree.Product.ID, 0, true)
	if err != nil {
		t.Fatalf("resolve default version: %v", err)
	}

	// 创建用户：admin、模块负责人 walOwner、无关开发者 outsider
	_, adminJWT := createTestUser(t, db, "cat-admin", config.AdminRole)
	walOwner, walOwnerJWT := createTestUser(t, db, "cat-wal-owner", "developer")
	_, outsiderJWT := createTestUser(t, db, "cat-outsider", "developer")

	// 给 tree.Module 绑定 walOwner 为负责人，并绑定架构进程 wal
	walProc := models.ArchProcess{ProductID: tree.Product.ID, Code: "wal", Name: "wal"}
	if err := db.Create(&walProc).Error; err != nil {
		t.Fatalf("create walProc: %v", err)
	}
	if err := db.Create(&models.ModuleProcessBinding{
		ProductID:       tree.Product.ID,
		ModuleElementID: tree.Module.ID,
		ArchProcessID:   walProc.ID,
	}).Error; err != nil {
		t.Fatalf("bind module->proc: %v", err)
	}
	if err := db.Model(&models.PlatformArchElement{}).
		Where("id = ?", tree.Module.ID).
		Update("owner_id", walOwner.ID).Error; err != nil {
		t.Fatalf("assign element owner: %v", err)
	}

	// 写入激活 Proto 描述集（含正常消息与重名短名 StatusMsg）
	f1 := makeEventProtoFile("wa/wal/wac_status.proto", "wa.wal", "WACStatusChangedMsg", "StatusMsg")
	f2 := makeEventProtoFile("sc/ctrl/sc_status.proto", "sc.ctrl", "StatusMsg")
	fp := seedActiveProtoSchemaInVersion(t, db, tree.Product.ID, ver.ID, "wal-bundle",
		[]string{"wa/wal/wac_status.proto", "sc/ctrl/sc_status.proto"}, buildEventTestFDS(t, f1, f2))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	postImport := func(jwt, query string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/contract-event-catalog/import?"+query, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		req.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. dry_run=true：覆盖 MATCHED / AMBIGUOUS(含候选) / NOT_FOUND / topic>63B / XOR / C_STRUCT 静态越界
	dryManifest := map[string]any{
		"schema_version": "1.0",
		"events": []map[string]any{
			{
				"topic":          "WAC_STATUS_TOPIC_CHANGED",
				"payload_format": "PROTOBUF",
				"payload_type":   "wa.wal.WACStatusChangedMsg",
				"publishers":     []string{"wal"},
			},
			{
				"topic":          "AMBIG_TOPIC",
				"payload_format": "PROTOBUF",
				"payload_type":   "StatusMsg",
				"publishers":     []string{"wal"},
			},
			{
				"topic":          "MISSING_TOPIC",
				"payload_format": "PROTOBUF",
				"payload_type":   "wa.wal.DoesNotExist",
				"publishers":     []string{"wal"},
			},
			{
				"topic":          strings.Repeat("T", 64),
				"payload_format": "RAW_BYTES",
			},
			{
				"topic":          "BOTH_SET",
				"is_dynamic":     true,
				"topic_pattern":  "BOTH_{id}",
				"payload_format": "RAW_BYTES",
			},
			{
				"topic":          "BAD_CSTRUCT",
				"payload_format": "C_STRUCT",
				"payload_type":   "BadMsg",
				"struct_size":    8,
				"struct_layout":  []map[string]any{{"name": "x", "type": "uint64_le", "offset": 4}},
			},
		},
	}
	wDry := postImport(adminJWT, fmt.Sprintf("dry_run=true&version_id=%d", ver.ID), dryManifest)
	if wDry.Code != http.StatusOK {
		t.Fatalf("dry_run got %d, want 200 (body=%s)", wDry.Code, wDry.Body.String())
	}
	var dryResp struct {
		DescriptorFingerprint string                                  `json:"descriptor_fingerprint"`
		Summary               handlers.EventCatalogImportSummary      `json:"summary"`
		Items                 []handlers.EventCatalogImportItemReport `json:"items"`
	}
	if err := json.Unmarshal(wDry.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("unmarshal dry_run: %v", err)
	}
	if dryResp.DescriptorFingerprint != fp {
		t.Fatalf("fingerprint=%q want %q", dryResp.DescriptorFingerprint, fp)
	}
	if dryResp.Summary.Matched != 1 || dryResp.Summary.Ambiguous != 1 || dryResp.Summary.NotFound != 1 || dryResp.Summary.Invalid != 5 {
		t.Fatalf("unexpected dry_run summary: %+v", dryResp.Summary)
	}
	if len(dryResp.Items[1].Candidates) != 2 {
		t.Fatalf("AMBIGUOUS item must include 2 candidates, got %+v", dryResp.Items[1].Candidates)
	}

	// 2. 指纹不匹配 -> 409 Conflict
	wFP := postImport(adminJWT, fmt.Sprintf("dry_run=false&version_id=%d&descriptor_fingerprint=wrong-fp", ver.ID), map[string]any{
		"schema_version": "1.0",
		"events":         []map[string]any{{"topic": "WAC_STATUS_TOPIC_CHANGED", "payload_format": "RAW_BYTES"}},
	})
	if wFP.Code != http.StatusConflict {
		t.Fatalf("fingerprint mismatch got %d, want 409 (body=%s)", wFP.Code, wFP.Body.String())
	}

	// 3. 逐条权限校验：非负责人 outsider 导入 wal 的 topic -> 403；walOwner 导入自己的 topic -> 200；walOwner 导入无归属/他模块 topic -> 403
	walManifest := map[string]any{
		"schema_version": "1.0",
		"events": []map[string]any{
			{
				"topic":          "WAC_STATUS_TOPIC_CHANGED",
				"payload_format": "PROTOBUF",
				"payload_type":   "wa.wal.WACStatusChangedMsg",
				"publishers":     []string{"wal"},
				"stateful":       false,
			},
			{
				"is_dynamic":     true,
				"topic_pattern":  "UNIT_STATUS_{id}",
				"payload_format": "RAW_BYTES",
				"publishers":     []string{"wal"},
			},
			{
				"is_dynamic":     true,
				"topic_pattern":  "DEVICE_ALARM_{id}",
				"payload_format": "RAW_BYTES",
				"publishers":     []string{"wal"},
			},
		},
	}
	if w := postImport(outsiderJWT, fmt.Sprintf("dry_run=false&version_id=%d&descriptor_fingerprint=%s", ver.ID, fp), walManifest); w.Code != http.StatusForbidden {
		t.Fatalf("outsider import got %d, want 403 (body=%s)", w.Code, w.Body.String())
	}
	// 模块负责人第一次导入（含 2 个 is_dynamic=true 模板）-> 200
	if w := postImport(walOwnerJWT, fmt.Sprintf("dry_run=false&version_id=%d&descriptor_fingerprint=%s", ver.ID, fp), walManifest); w.Code != http.StatusOK {
		t.Fatalf("walOwner first import got %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	// 连续第二次导入同一清单（含 2 个 is_dynamic=true 模板）-> 幂等去重不报错
	if w := postImport(walOwnerJWT, fmt.Sprintf("dry_run=false&version_id=%d&descriptor_fingerprint=%s", ver.ID, fp), walManifest); w.Code != http.StatusOK {
		t.Fatalf("walOwner second import (idempotent dynamic dedup) got %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	var catCount int64
	db.Model(&models.ContractEventCatalog{}).Where("product_id = ? AND version_id = ?", tree.Product.ID, ver.ID).Count(&catCount)
	if catCount != 3 {
		t.Fatalf("expected 3 deduplicated catalogs (1 exact + 2 dynamic), got %d", catCount)
	}

	// 4. 目录更新绝不自动开启 inject_enabled 且绝不篡改存量已批准绑定锁定的 catalog_sha256
	var wacCat models.ContractEventCatalog
	if err := db.Where("product_id = ? AND version_id = ? AND topic = ?", tree.Product.ID, ver.ID, "WAC_STATUS_TOPIC_CHANGED").First(&wacCat).Error; err != nil {
		t.Fatalf("load wac catalog: %v", err)
	}
	origLockedSHA := wacCat.CatalogSHA256
	approvedBinding := models.ContractEventBinding{
		ProductID:           tree.Product.ID,
		VersionID:           ver.ID,
		Topic:               "WAC_STATUS_TOPIC_CHANGED",
		PayloadSchema:       "wa.wal.WACStatusChangedMsg",
		CorrelationField:    "code",
		Status:              models.EventBindingStatusEnabled,
		Stateful:            true,
		Enabled:             true,
		InjectEnabled:       true,
		CatalogID:           &wacCat.ID,
		LockedCatalogSHA256: origLockedSHA,
	}
	if err := db.Create(&approvedBinding).Error; err != nil {
		t.Fatalf("create approved binding: %v", err)
	}

	// 管理员重新导入修改该目录定义（改 payload_format=RAW_BYTES 改变 catalog_sha256）
	wUpd := postImport(adminJWT, fmt.Sprintf("dry_run=false&version_id=%d&descriptor_fingerprint=%s", ver.ID, fp), map[string]any{
		"schema_version": "1.0",
		"events": []map[string]any{{
			"topic":          "WAC_STATUS_TOPIC_CHANGED",
			"payload_format": "RAW_BYTES",
			"publishers":     []string{"wal"},
		}},
	})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("admin update catalog got %d, want 200 (body=%s)", wUpd.Code, wUpd.Body.String())
	}
	if !strings.Contains(wUpd.Body.String(), "locked_catalog_sha256") && !strings.Contains(wUpd.Body.String(), "catalog_sha256") {
		t.Fatalf("expected warning about locked catalog_sha256, body=%s", wUpd.Body.String())
	}
	var reloadedBinding models.ContractEventBinding
	db.First(&reloadedBinding, approvedBinding.ID)
	if reloadedBinding.LockedCatalogSHA256 != origLockedSHA || !reloadedBinding.InjectEnabled {
		t.Fatalf("catalog re-import MUST NOT mutate approved binding locked_catalog_sha256: got %q want %q", reloadedBinding.LockedCatalogSHA256, origLockedSHA)
	}
}

func TestADR46_M46B_VersionedObservationDecodeAndCandidatePrivacy(t *testing.T) {
	db := testutil.SetupContractDB(t)
	origDB := models.DB
	origCfg := config.AppConfig
	models.DB = db
	config.AppConfig = config.Config{Auth: config.AuthSection{JWTSecret: "adr46-m46b-dec-secret-0123456789"}}
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	tree, err := models.SeedTestProductTree(db, "ADR46_DEC_PROD", nil)
	if err != nil {
		t.Fatalf("seed product tree: %v", err)
	}
	v1, err := models.ResolveProductVersion(db, tree.Product.ID, 0, true)
	if err != nil {
		t.Fatalf("resolve v1: %v", err)
	}
	// 创建 v2 并设为新默认版本，验证录制于 v1 的会话仍按 v1 快照解码
	v2 := models.ProductVersion{
		ProductID:   tree.Product.ID,
		VersionCode: "v2.0",
		Name:        "v2.0",
		Status:      models.VersionActive,
		IsDefault:   false,
	}
	if err := db.Create(&v2).Error; err != nil {
		t.Fatalf("create v2: %v", err)
	}

	// v1 含 WACStatusChangedMsg
	fV1 := makeEventProtoFile("wa/wal/wac_status.proto", "wa.wal", "WACStatusChangedMsg")
	fpV1 := seedActiveProtoSchemaInVersion(t, db, tree.Product.ID, v1.ID, "wal-v1", []string{"wa/wal/wac_status.proto"}, buildEventTestFDS(t, fV1))
	// v2 不含该消息，且切换为产品默认版本
	fV2 := makeEventProtoFile("other/v2.proto", "other.v2", "OtherMsg")
	_ = seedActiveProtoSchemaInVersion(t, db, tree.Product.ID, v2.ID, "other-v2", []string{"other/v2.proto"}, buildEventTestFDS(t, fV2))
	db.Model(&models.ProductVersion{}).Where("id = ?", v1.ID).Update("is_default", false)
	db.Model(&models.ProductVersion{}).Where("id = ?", v2.ID).Update("is_default", true)

	// 在 v1 中创建 PROTOBUF 目录与 C_STRUCT 目录
	if err := models.UpsertEventCatalog(db, &models.ContractEventCatalog{
		ProductID:     tree.Product.ID,
		VersionID:     v1.ID,
		Topic:         "WAC_STATUS_TOPIC_CHANGED",
		PayloadFormat: models.EventPayloadFormatProtobuf,
		PayloadType:   "wa.wal.WACStatusChangedMsg",
		ProtoFile:     "wa/wal/wac_status.proto",
		DecodeEnabled: true,
	}); err != nil {
		t.Fatalf("upsert pb catalog: %v", err)
	}
	if err := models.UpsertEventCatalog(db, &models.ContractEventCatalog{
		ProductID:            tree.Product.ID,
		VersionID:            v1.ID,
		Topic:                "MSC_PARA_EVENT",
		PayloadFormat:        models.EventPayloadFormatCStruct,
		PayloadType:          "SCActionResultAvailableMsg",
		StructSize:           16,
		StructLayout:         datatypes.JSON(`[{"name":"errorCode","type":"uint64_le","offset":0},{"name":"actionId","type":"int32_le","offset":8,"is_correlation":true},{"name":"isCancelled","type":"int32_le","offset":12}]`),
		DecodeEnabled:        true,
		StatefulHint:         true,
		CorrelationFieldHint: "actionId",
	}); err != nil {
		t.Fatalf("upsert cstruct catalog: %v", err)
	}

	// 编码一条真实 Protobuf 二进制载荷
	regV1, err := decoder.LoadVersion(db, tree.Product.ID, v1.ID)
	if err != nil {
		t.Fatalf("load v1 reg: %v", err)
	}
	lk := regV1.LookupEventMessageDescriptor(tree.Product.ID, "wa.wal.WACStatusChangedMsg", "wa/wal/wac_status.proto")
	dyn := dynamicpb.NewMessage(lk.Entry.Desc)
	dyn.Set(lk.Entry.Desc.Fields().ByName("code"), dyn.Descriptor().Fields().ByName("code").Default())
	// set code=77, state="ACTIVE"
	rawPB, _ := proto.Marshal(&descriptorpb.SourceCodeInfo{}) // fallback overwritten below
	{
		msg := dynamicpb.NewMessage(lk.Entry.Desc)
		fields := lk.Entry.Desc.Fields()
		msg.Set(fields.ByName("code"), msg.NewField(fields.ByName("code")))
		// directly encode field 1=77 (varint), field 2="ACTIVE"
		rawPB = []byte{0x08, 77, 0x12, 6, 'A', 'C', 'T', 'I', 'V', 'E'}
	}

	userA, jwtA := createTestUser(t, db, "user-a", "developer")
	userB, _ := createTestUser(t, db, "user-b", "developer")

	// 会话 1 (User A, v1 有效快照)
	snapsV1, _ := json.Marshal(map[uint64]models.ContractSnapshot{
		1: {VersionID: v1.ID, Fingerprint: fpV1},
	})
	sessA := models.RecordingSession{
		ProductID:         tree.Product.ID,
		SessionNo:         "REC-DEC-A",
		Name:              "UserA 录制",
		Scope:             models.ScopeShared,
		OwnerID:           userA.ID,
		Status:            models.SessionStatusCompleted,
		ContractSnapshots: datatypes.JSON(snapsV1),
	}
	db.Create(&sessA)

	// 会话 2 (User A, 损坏的快照指纹 — 必须报 SNAPSHOT_ERROR 回退 Hex，绝不静默改用默认版本)
	snapsBad, _ := json.Marshal(map[uint64]models.ContractSnapshot{
		1: {VersionID: v1.ID, Fingerprint: "stale-fingerprint-999"},
	})
	sessBadSnap := models.RecordingSession{
		ProductID:         tree.Product.ID,
		SessionNo:         "REC-DEC-BAD",
		Name:              "损坏快照录制",
		Scope:             models.ScopePrivate,
		OwnerID:           userA.ID,
		Status:            models.SessionStatusCompleted,
		ContractSnapshots: datatypes.JSON(snapsBad),
	}
	db.Create(&sessBadSnap)

	// 会话 3 (User B, PRIVATE — User A 候选视图绝不可见!)
	sessBPriv := models.RecordingSession{
		ProductID: tree.Product.ID,
		SessionNo: "REC-PRIV-B",
		Name:      "UserB 私有录制",
		Scope:     models.ScopePrivate,
		OwnerID:   userB.ID,
		Status:    models.SessionStatusCompleted,
	}
	db.Create(&sessBPriv)

	opm := &models.PubsubObservationPartitionManager{}
	now := time.Now().UTC()
	_, _ = opm.EnsureDailyPartition(db, now)

	// 16B C_STRUCT 正常载荷 + 8B 越界载荷
	rawCStructOK := make([]byte, 16)
	binary.LittleEndian.PutUint64(rawCStructOK[0:8], 0)
	binary.LittleEndian.PutUint32(rawCStructOK[8:12], 5566)
	binary.LittleEndian.PutUint32(rawCStructOK[12:16], 0)

	obsPB := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessA.ID, SourceSeq: 1,
		ArchProcessID: 101, Side: models.EventSideDeliver, Topic: "WAC_STATUS_TOPIC_CHANGED",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: rawPB, OrigLen: uint32(len(rawPB)), SampleRate: 1,
	}
	obsBadSnap := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessBadSnap.ID, SourceSeq: 2,
		ArchProcessID: 101, Side: models.EventSideDeliver, Topic: "WAC_STATUS_TOPIC_CHANGED",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: rawPB, OrigLen: uint32(len(rawPB)), SampleRate: 1,
	}
	obsCStructOK := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessA.ID, SourceSeq: 3,
		ArchProcessID: 101, Side: models.EventSideDeliver, Topic: "MSC_PARA_EVENT",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: rawCStructOK, OrigLen: 16, SampleRate: 1,
	}
	obsCStructOOB := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessA.ID, SourceSeq: 4,
		ArchProcessID: 101, Side: models.EventSideDeliver, Topic: "MSC_PARA_EVENT",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: rawCStructOK[:8], OrigLen: 8, SampleRate: 1,
	}
	obsTrunc := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessA.ID, SourceSeq: 5,
		ArchProcessID: 101, Side: models.EventSideDeliver, Topic: "WAC_STATUS_TOPIC_CHANGED",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: rawPB, OrigLen: 5000, Truncated: true, SampleRate: 1,
	}
	obsSecretB := models.PubsubObservationRecord{
		OccurredAt: now, ProductID: tree.Product.ID, VersionID: v1.ID, AgentID: 1, SessionID: sessBPriv.ID, SourceSeq: 6,
		ArchProcessID: 202, Side: models.EventSidePub, Topic: "SECRET_USER_B_PRIVATE_TOPIC",
		EnvelopeStatus: models.EnvelopeStatusOK, PayloadBytes: []byte("topsecret"), OrigLen: 9, SampleRate: 1,
	}
	for _, r := range []*models.PubsubObservationRecord{&obsPB, &obsBadSnap, &obsCStructOK, &obsCStructOOB, &obsTrunc, &obsSecretB} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("create obs %s: %v", r.Topic, err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	getJSON := func(path, jwt string) (int, []byte) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+jwt)
		req.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}

	// 1. 版本化 PROTOBUF 解码（即使默认版本已切到 v2，仍按 v1 快照解码成功！）
	code, body := getJSON(fmt.Sprintf("/api/pubsub-observations/%d", obsPB.ID), jwtA)
	if code != http.StatusOK {
		t.Fatalf("obsPB detail got %d: %s", code, string(body))
	}
	var detPB handlers.PubsubObservationDetailDTO
	_ = json.Unmarshal(body, &detPB)
	if detPB.DecodeStatus != "OK" || !strings.Contains(string(detPB.DecodedJSON), "ACTIVE") || !strings.Contains(string(detPB.DecodedJSON), "77") {
		t.Fatalf("versioned PROTOBUF decode failed: status=%q err=%q json=%s", detPB.DecodeStatus, detPB.DecodeError, string(detPB.DecodedJSON))
	}

	// 2. 快照无法恢复 -> SNAPSHOT_ERROR 回退 Hex，绝不静默使用默认版本
	code, body = getJSON(fmt.Sprintf("/api/pubsub-observations/%d", obsBadSnap.ID), jwtA)
	var detBad handlers.PubsubObservationDetailDTO
	_ = json.Unmarshal(body, &detBad)
	if code != http.StatusOK || detBad.DecodeStatus != "SNAPSHOT_ERROR" || len(detBad.DecodedJSON) > 0 || detBad.PayloadHex == "" {
		t.Fatalf("expected SNAPSHOT_ERROR fallback to Hex, got code=%d det=%+v", code, detBad)
	}

	// 3. 声明式 C_STRUCT 解码正常 & 运行期越界报错
	code, body = getJSON(fmt.Sprintf("/api/pubsub-observations/%d", obsCStructOK.ID), jwtA)
	var detCS handlers.PubsubObservationDetailDTO
	_ = json.Unmarshal(body, &detCS)
	if code != http.StatusOK || detCS.DecodeStatus != "OK" || !strings.Contains(string(detCS.DecodedJSON), "5566") {
		t.Fatalf("C_STRUCT decode failed: code=%d det=%+v", code, detCS)
	}
	code, body = getJSON(fmt.Sprintf("/api/pubsub-observations/%d", obsCStructOOB.ID), jwtA)
	var detOOB handlers.PubsubObservationDetailDTO
	_ = json.Unmarshal(body, &detOOB)
	if code != http.StatusOK || detOOB.DecodeStatus != "DECODE_ERROR" || len(detOOB.DecodedJSON) > 0 {
		t.Fatalf("C_STRUCT runtime out-of-bounds must return DECODE_ERROR, got code=%d det=%+v", code, detOOB)
	}

	// 4. truncated=true 禁止产出可信解码
	code, body = getJSON(fmt.Sprintf("/api/pubsub-observations/%d", obsTrunc.ID), jwtA)
	var detTrunc handlers.PubsubObservationDetailDTO
	_ = json.Unmarshal(body, &detTrunc)
	if code != http.StatusOK || detTrunc.DecodeStatus != "TRUNCATED" || len(detTrunc.DecodedJSON) > 0 {
		t.Fatalf("truncated record must NOT decode, got code=%d det=%+v", code, detTrunc)
	}

	// 5. 跨会话候选视图先按可见会话过滤再聚合：User A 看不到 User B 的 PRIVATE topic，且标注「基于留样统计」
	code, body = getJSON(fmt.Sprintf("/api/pubsub-observations/candidates?version_id=%d", v1.ID), jwtA)
	if code != http.StatusOK {
		t.Fatalf("candidates got %d: %s", code, string(body))
	}
	if strings.Contains(string(body), "SECRET_USER_B_PRIVATE_TOPIC") {
		t.Fatalf("O-1 violation: User A candidate view leaked User B PRIVATE session topic! body=%s", string(body))
	}
	if !strings.Contains(string(body), "基于留样统计") {
		t.Fatalf("candidates response must explicitly label 基于留样统计, body=%s", string(body))
	}

	// 6. 勾选 DELIVER 候选生成 DRAFT 草稿：仅填 subscriber_process_id，不填 publisher_process_id，且不遮蔽全局有效绑定
	globalBinding := models.ContractEventBinding{
		ProductID: tree.Product.ID, VersionID: 0, Topic: "WAC_STATUS_TOPIC_CHANGED",
		PayloadSchema: "wa.wal.WACStatusChangedMsg", Status: models.EventBindingStatusEnabled, Enabled: true, Stateful: false,
	}
	db.Create(&globalBinding)

	draftReqBody, _ := json.Marshal(map[string]any{
		"version_id": v1.ID,
		"items": []map[string]any{{
			"topic":           "WAC_STATUS_TOPIC_CHANGED",
			"side":            "DELIVER",
			"arch_process_id": 101,
		}},
	})
	reqDraft := httptest.NewRequest(http.MethodPost, "/api/pubsub-observations/candidates/draft-bindings", bytes.NewReader(draftReqBody))
	reqDraft.Header.Set("Content-Type", "application/json")
	reqDraft.Header.Set("Authorization", "Bearer "+jwtA)
	reqDraft.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
	wDraft := httptest.NewRecorder()
	r.ServeHTTP(wDraft, reqDraft)
	if wDraft.Code != http.StatusCreated {
		t.Fatalf("create draft bindings got %d: %s", wDraft.Code, wDraft.Body.String())
	}
	var draftResp struct {
		Created []models.ContractEventBinding `json:"created"`
	}
	_ = json.Unmarshal(wDraft.Body.Bytes(), &draftResp)
	if len(draftResp.Created) != 1 {
		t.Fatalf("expected 1 draft created, got %+v", draftResp)
	}
	d := draftResp.Created[0]
	if d.Status != models.EventBindingStatusDraft || d.Enabled || d.InjectEnabled {
		t.Fatalf("candidate draft must be DRAFT/disabled/no-inject, got %+v", d)
	}
	if d.PublisherProcessID != nil || d.SubscriberProcessID == nil || *d.SubscriberProcessID != 101 {
		t.Fatalf("DELIVER candidate MUST populate subscriber_process_id only (never publisher), got pub=%v sub=%v", d.PublisherProcessID, d.SubscriberProcessID)
	}

	// 验证 DRAFT 不参与 EffectiveEventBindings 且不遮蔽全局有效项
	eff, err := models.EffectiveEventBindings(db, tree.Product.ID, v1.ID)
	if err != nil {
		t.Fatalf("EffectiveEventBindings: %v", err)
	}
	if len(eff) != 1 || eff[0].ID != globalBinding.ID {
		t.Fatalf("DRAFT must NOT enter EffectiveEventBindings or shadow global ENABLED binding, got %+v", eff)
	}

	// 7. B 类事件 (stateful=false) 开启 inject_enabled=true 必须被 422 拒绝
	_, adminJWT := createTestUser(t, db, "bclass-admin", config.AdminRole)
	bClassReq, _ := json.Marshal(map[string]any{
		"topic":          "B_CLASS_NOTIFY",
		"payload_schema": "wa.wal.WACStatusChangedMsg",
		"status":         "ENABLED",
		"stateful":       false,
		"inject_enabled": true,
	})
	reqB := httptest.NewRequest(http.MethodPost, "/api/contract-event-bindings", bytes.NewReader(bClassReq))
	reqB.Header.Set("Content-Type", "application/json")
	reqB.Header.Set("Authorization", "Bearer "+adminJWT)
	reqB.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
	wB := httptest.NewRecorder()
	r.ServeHTTP(wB, reqB)
	if wB.Code != http.StatusUnprocessableEntity {
		t.Fatalf("B-class (stateful=false) with inject_enabled=true must return 422, got %d (%s)", wB.Code, wB.Body.String())
	}

	// 8. 静态目录候选（side 为空）即使携带 arch_process_id 也绝不猜测填入 publisher_process_id (ADR-46 D4.3)
	staticDraftReq, _ := json.Marshal(map[string]any{
		"version_id": v1.ID,
		"items": []map[string]any{{
			"topic":           "STATIC_NO_SIDE_TOPIC",
			"side":            "",
			"arch_process_id": 101,
		}},
	})
	reqSD := httptest.NewRequest(http.MethodPost, "/api/pubsub-observations/candidates/draft-bindings", bytes.NewReader(staticDraftReq))
	reqSD.Header.Set("Content-Type", "application/json")
	reqSD.Header.Set("Authorization", "Bearer "+jwtA)
	reqSD.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
	wSD := httptest.NewRecorder()
	r.ServeHTTP(wSD, reqSD)
	if wSD.Code != http.StatusCreated {
		t.Fatalf("static draft got %d: %s", wSD.Code, wSD.Body.String())
	}
	var sdResp struct {
		Created []models.ContractEventBinding `json:"created"`
	}
	_ = json.Unmarshal(wSD.Body.Bytes(), &sdResp)
	if len(sdResp.Created) != 1 || sdResp.Created[0].PublisherProcessID != nil || sdResp.Created[0].SubscriberProcessID != nil {
		t.Fatalf("empty side candidate must leave publisher/subscriber nil, got %+v", sdResp.Created)
	}

	// 9. 清单内完全相同的重复条目自动去重，不双计 summary.created
	dupManifest, _ := json.Marshal(map[string]any{
		"schema_version": "1.0",
		"events": []map[string]any{
			{"topic": "DUP_IDENTICAL_TOPIC", "payload_format": "RAW_BYTES", "description": "same"},
			{"topic": "DUP_IDENTICAL_TOPIC", "payload_format": "RAW_BYTES", "description": "same"},
		},
	})
	reqDup := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/contract-event-catalog/import?dry_run=false&version_id=%d", v1.ID), bytes.NewReader(dupManifest))
	reqDup.Header.Set("Content-Type", "application/json")
	reqDup.Header.Set("Authorization", "Bearer "+adminJWT)
	reqDup.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
	wDup := httptest.NewRecorder()
	r.ServeHTTP(wDup, reqDup)
	if wDup.Code != http.StatusOK {
		t.Fatalf("duplicate identical manifest import got %d: %s", wDup.Code, wDup.Body.String())
	}
	var dupResp struct {
		Summary handlers.EventCatalogImportSummary `json:"summary"`
	}
	_ = json.Unmarshal(wDup.Body.Bytes(), &dupResp)
	if dupResp.Summary.Created != 1 || dupResp.Summary.Unchanged != 1 {
		t.Fatalf("expected created=1 unchanged=1 for duplicate identical items, got %+v", dupResp.Summary)
	}

	// 10. arch_process_ids 过滤时仍通过 publishers_hint/subscribers_hint 并入静态目录
	ap := models.ArchProcess{ProductID: tree.Product.ID, Code: "wal_proc_code", Name: "WALProc"}
	if err := db.Create(&ap).Error; err != nil {
		t.Fatalf("create arch process: %v", err)
	}
	staticCat := models.ContractEventCatalog{
		ProductID:      tree.Product.ID,
		VersionID:      v1.ID,
		Topic:          "WAL_HINT_ONLY_STATIC",
		PayloadFormat:  models.EventPayloadFormatRawBytes,
		DecodeEnabled:  true,
		PublishersHint: datatypes.JSON(`["wal_proc_code"]`),
	}
	if err := models.UpsertEventCatalog(db, &staticCat); err != nil {
		t.Fatalf("upsert staticCat: %v", err)
	}
	reqArchCand := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/pubsub-observations/candidates?version_id=%d&arch_process_ids=%d", v1.ID, ap.ID), nil)
	reqArchCand.Header.Set("Authorization", "Bearer "+jwtA)
	reqArchCand.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
	wArchCand := httptest.NewRecorder()
	r.ServeHTTP(wArchCand, reqArchCand)
	if wArchCand.Code != http.StatusOK {
		t.Fatalf("arch filtered candidates got %d: %s", wArchCand.Code, wArchCand.Body.String())
	}
	var archCandResp struct {
		Items []handlers.PubsubCandidateDTO `json:"items"`
	}
	_ = json.Unmarshal(wArchCand.Body.Bytes(), &archCandResp)
	foundStaticByHint := false
	for _, it := range archCandResp.Items {
		if it.Topic == "WAL_HINT_ONLY_STATIC" && it.Source == "STATIC_CATALOG" {
			foundStaticByHint = true
		}
	}
	if !foundStaticByHint {
		t.Fatalf("expected static catalog entry matching arch_process_ids via publishers_hint, got %+v", archCandResp.Items)
	}
}

func TestListContractEventCatalogs_SummaryBindingAggAndPagination(t *testing.T) {
	db := testutil.SetupContractDB(t)
	origDB := models.DB
	origCfg := config.AppConfig
	models.DB = db
	config.AppConfig = config.Config{Auth: config.AuthSection{JWTSecret: "event-catalog-list-secret-0123456789"}}
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	tree, err := models.SeedTestProductTree(db, "CAT_LIST_PROD", nil)
	if err != nil {
		t.Fatalf("seed product tree: %v", err)
	}
	ver, err := models.ResolveProductVersion(db, tree.Product.ID, 0, true)
	if err != nil {
		t.Fatalf("resolve default version: %v", err)
	}
	_, userJWT := createTestUser(t, db, "cat-list-user", "developer")

	cStructLayout := datatypes.JSON(`[{"name":"errorCode","type":"uint64_le","offset":0},{"name":"actionId","type":"int32_le","offset":8,"is_correlation":true},{"name":"isCancelled","type":"int32_le","offset":12}]`)
	seedCats := []models.ContractEventCatalog{
		{
			ProductID:            tree.Product.ID,
			VersionID:            ver.ID,
			Topic:                "MSC_PARA_EVENT",
			PayloadFormat:        models.EventPayloadFormatCStruct,
			PayloadType:          "SCActionResultAvailableMsg",
			StructSize:           16,
			StructLayout:         cStructLayout,
			DecodeEnabled:        true,
			StatefulHint:         true,
			CorrelationFieldHint: "actionId",
			PublishersHint:       datatypes.JSON(`["sc"]`),
			SubscribersHint:      datatypes.JSON(`["wal"]`),
			Description:          "测量端异步动作结果",
		},
		{
			ProductID:       tree.Product.ID,
			VersionID:       ver.ID,
			Topic:           "WAC_STATUS_CHANGED",
			PayloadFormat:   models.EventPayloadFormatProtobuf,
			PayloadType:     "wa.wal.WACStatusChangedMsg",
			ProtoFile:       "wa/wal/WALServiceMsg.proto",
			DecodeEnabled:   true,
			PublishersHint:  datatypes.JSON(`["wal_pub"]`),
			SubscribersHint: datatypes.JSON(`["ui"]`),
			Description:     "状态变更通知",
		},
		{
			ProductID:     tree.Product.ID,
			VersionID:     ver.ID,
			Topic:         "RAW_NOTIFY_ALPHA",
			PayloadFormat: models.EventPayloadFormatRawBytes,
			DecodeEnabled: true,
			Description:   "原始通知",
		},
		{
			ProductID:     tree.Product.ID,
			VersionID:     ver.ID,
			IsDynamic:     true,
			TopicPattern:  "UNIT_STATUS_{unitId}",
			PayloadFormat: models.EventPayloadFormatRawBytes,
			DecodeEnabled: true,
			Description:   "动态模板",
		},
	}
	for i := range seedCats {
		if err := models.UpsertEventCatalog(db, &seedCats[i]); err != nil {
			t.Fatalf("upsert seed catalog %d: %v", i, err)
		}
	}

	// 为 MSC_PARA_EVENT 创建 ENABLED+inject+锁定指纹不一致 的绑定 + 1 条 DRAFT 绑定
	// 为 WAC_STATUS_CHANGED 创建 1 条 DRAFT 绑定
	b1 := models.ContractEventBinding{
		ProductID:           tree.Product.ID,
		VersionID:           ver.ID,
		Topic:               "MSC_PARA_EVENT",
		PayloadSchema:       "SCActionResultAvailableMsg",
		CorrelationField:    "actionId",
		Status:              models.EventBindingStatusEnabled,
		Stateful:            true,
		Enabled:             true,
		InjectEnabled:       true,
		LockedCatalogSHA256: "outdated-sha-000000",
	}
	b2 := models.ContractEventBinding{
		ProductID:     tree.Product.ID,
		VersionID:     0, // 全局绑定同样应聚合
		Topic:         "MSC_PARA_EVENT",
		PayloadSchema: "SCActionResultAvailableMsg",
		Status:        models.EventBindingStatusDraft,
		Enabled:       false,
	}
	b3 := models.ContractEventBinding{
		ProductID:     tree.Product.ID,
		VersionID:     ver.ID,
		Topic:         "WAC_STATUS_CHANGED",
		PayloadSchema: "wa.wal.WACStatusChangedMsg",
		Status:        models.EventBindingStatusDraft,
		Enabled:       false,
	}
	for _, b := range []models.ContractEventBinding{b1, b2, b3} {
		if err := db.Create(&b).Error; err != nil {
			t.Fatalf("create binding: %v", err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	doGet := func(path string) (int, struct {
		Items    []handlers.EventCatalogListItemDTO `json:"items"`
		Total    int                                `json:"total"`
		Page     int                                `json:"page"`
		PageSize int                                `json:"page_size"`
		Summary  handlers.EventCatalogSummaryDTO    `json:"summary"`
	}) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+userJWT)
		req.Header.Set("X-Product-ID", fmt.Sprintf("%d", tree.Product.ID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out struct {
			Items    []handlers.EventCatalogListItemDTO `json:"items"`
			Total    int                                `json:"total"`
			Page     int                                `json:"page"`
			PageSize int                                `json:"page_size"`
			Summary  handlers.EventCatalogSummaryDTO    `json:"summary"`
		}
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("unmarshal %s: %v", path, err)
			}
		}
		return w.Code, out
	}

	// 1. 不传分页参数，向后兼容返回全部 + 准确汇总与绑定聚合
	code, all := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d", ver.ID))
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if all.Total != 4 || len(all.Items) != 4 {
		t.Fatalf("expected 4 items, got total=%d len=%d", all.Total, len(all.Items))
	}
	if all.Summary.Total != 4 || all.Summary.Protobuf != 1 || all.Summary.CStruct != 1 ||
		all.Summary.RawBytes != 2 || all.Summary.Dynamic != 1 || all.Summary.Stateful != 1 ||
		all.Summary.Bound != 2 || all.Summary.DraftBound != 1 {
		t.Fatalf("unexpected summary: %+v", all.Summary)
	}
	byTopic := map[string]handlers.EventCatalogListItemDTO{}
	for _, it := range all.Items {
		byTopic[it.Topic] = it
	}
	msc := byTopic["MSC_PARA_EVENT"]
	if msc.BindingCount != 2 || msc.BindingStatus != models.EventBindingStatusEnabled || !msc.InjectEnabled || !msc.HasDefinitionDrift {
		t.Fatalf("unexpected MSC_PARA_EVENT agg: %+v", msc)
	}
	wac := byTopic["WAC_STATUS_CHANGED"]
	if wac.BindingCount != 1 || wac.BindingStatus != models.EventBindingStatusDraft || wac.InjectEnabled || wac.HasDefinitionDrift {
		t.Fatalf("unexpected WAC_STATUS_CHANGED agg: %+v", wac)
	}

	// 2. 分页验证
	code, paged := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&page=2&page_size=2", ver.ID))
	if code != http.StatusOK || paged.Total != 4 || len(paged.Items) != 2 || paged.Page != 2 || paged.PageSize != 2 {
		t.Fatalf("unexpected paged resp: code=%d total=%d len=%d page=%d pageSize=%d", code, paged.Total, len(paged.Items), paged.Page, paged.PageSize)
	}

	// 3. 筛选与发布方关键词搜索（summary 始终反映全量）
	code, sf := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&stateful_hint=true", ver.ID))
	if code != http.StatusOK || sf.Total != 1 || sf.Items[0].Topic != "MSC_PARA_EVENT" || sf.Summary.Total != 4 {
		t.Fatalf("unexpected stateful filter resp: code=%d total=%d summary=%+v", code, sf.Total, sf.Summary)
	}
	code, bound := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&binding_status=BOUND", ver.ID))
	if code != http.StatusOK || bound.Total != 2 {
		t.Fatalf("unexpected BOUND resp: code=%d total=%d", code, bound.Total)
	}
	code, unbound := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&binding_status=UNBOUND", ver.ID))
	if code != http.StatusOK || unbound.Total != 2 {
		t.Fatalf("unexpected UNBOUND resp: code=%d total=%d", code, unbound.Total)
	}
	code, draft := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&binding_status=DRAFT", ver.ID))
	if code != http.StatusOK || draft.Total != 1 || draft.Items[0].Topic != "WAC_STATUS_CHANGED" {
		t.Fatalf("unexpected DRAFT resp: code=%d total=%d", code, draft.Total)
	}
	code, searched := doGet(fmt.Sprintf("/api/contract-event-catalog?version_id=%d&search=wal_pub", ver.ID))
	if code != http.StatusOK || searched.Total != 1 || searched.Items[0].Topic != "WAC_STATUS_CHANGED" {
		t.Fatalf("unexpected publisher search resp: code=%d total=%d", code, searched.Total)
	}
}
